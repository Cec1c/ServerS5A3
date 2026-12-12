package pvf

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	pvfImgMagic           = "PVFIMG01"
	pvfImgVersion         = 1
	pvfImgHeaderSize      = 224
	pvfImgFileRecordSize  = 64
	pvfImgHashBucketSize  = 16
	pvfImgGroupRecordSize = 16
	pvfImgEmptyBucketIdx  = ^uint32(0)

	pvfImageModeEnv = "DNFBRIDGE_PVF_IMAGE"
	pvfImagePathEnv = "DNFBRIDGE_PVF_IMAGE_PATH"
)

type mappedImage struct {
	path        string
	data        []byte
	unmap       func() error
	closeOnce   sync.Once
	format      ArchiveFormat
	sourceSize  int64
	sourceSHA   [32]byte
	fileCount   int
	groupCount  int
	bucketCount uint64
	bucketMask  uint64
	scanCount   int

	fileTable  []byte
	hashTable  []byte
	scanOrder  []byte
	groupTable []byte
	pathArena  []byte
	strA       []byte
	strW       []byte
	textArena  []byte
	rawSection []byte
}

func pvfImageModeDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(pvfImageModeEnv))) {
	case "0", "false", "off", "no", "disable", "disabled":
		return true
	default:
		return false
	}
}

func resolvePVFImagePath(pvfPath string) string {
	if pvfImageModeDisabled() {
		return ""
	}
	if explicit := strings.TrimSpace(os.Getenv(pvfImagePathEnv)); explicit != "" {
		return explicit
	}
	if strings.TrimSpace(pvfPath) == "" {
		return ""
	}
	return pvfPath + ".img"
}

func hashFileStreaming(path string, maxBytes int64) (int64, [32]byte, error) {
	var zero [32]byte
	f, err := os.Open(path)
	if err != nil {
		return 0, zero, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, zero, err
	}
	if !info.Mode().IsRegular() {
		return 0, zero, fmt.Errorf("pvf path %q is not a regular file", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return 0, zero, fmt.Errorf("%w: got %d want <= %d", ErrTooLarge, info.Size(), maxBytes)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, zero, err
	}
	if maxBytes > 0 && n > maxBytes {
		return 0, zero, fmt.Errorf("%w: got %d want <= %d", ErrTooLarge, n, maxBytes)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return n, sum, nil
}

func openMappedImage(imgPath string, expectedSize int64, expectedSHA [32]byte, checkSource bool) (*mappedImage, error) {
	data, unmap, err := mmapReadOnly(imgPath)
	if err != nil {
		return nil, err
	}
	img, err := parseMappedImage(imgPath, data, unmap, expectedSize, expectedSHA, checkSource)
	if err != nil {
		_ = unmap()
		return nil, err
	}
	return img, nil
}

func parseMappedImage(imgPath string, data []byte, unmap func() error, expectedSize int64, expectedSHA [32]byte, checkSource bool) (*mappedImage, error) {
	if len(data) < pvfImgHeaderSize {
		return nil, fmt.Errorf("%w: image header too short", ErrInvalidArchive)
	}
	if string(data[0:8]) != pvfImgMagic {
		return nil, fmt.Errorf("%w: bad pvf image magic", ErrInvalidArchive)
	}
	version := binary.LittleEndian.Uint32(data[8:12])
	if version != pvfImgVersion {
		return nil, fmt.Errorf("%w: unsupported pvf image version %d", ErrInvalidArchive, version)
	}
	rawFormat := binary.LittleEndian.Uint32(data[16:20])
	var format ArchiveFormat
	switch rawFormat {
	case 1:
		format = FormatNKPI
	case 2:
		format = FormatProtectedNKPI
	default:
		return nil, fmt.Errorf("%w: unsupported pvf image format %d", ErrInvalidArchive, rawFormat)
	}
	sourceSize := int64(binary.LittleEndian.Uint64(data[24:32]))
	var sourceSHA [32]byte
	copy(sourceSHA[:], data[32:64])
	if checkSource {
		if sourceSize != expectedSize || sourceSHA != expectedSHA {
			return nil, fmt.Errorf("%w: pvf image checksum/size mismatch with source pvf", ErrInvalidArchive)
		}
	}

	fileCount := int(binary.LittleEndian.Uint32(data[64:68]))
	groupCount := int(binary.LittleEndian.Uint32(data[68:72]))
	bucketCount := uint64(binary.LittleEndian.Uint32(data[72:76]))
	scanCount := int(binary.LittleEndian.Uint32(data[76:80]))
	if bucketCount == 0 || (bucketCount&(bucketCount-1)) != 0 {
		return nil, fmt.Errorf("%w: invalid hash bucket count %d", ErrInvalidArchive, bucketCount)
	}

	sliceSpan := func(hdrOff int) ([]byte, error) {
		off := binary.LittleEndian.Uint64(data[hdrOff : hdrOff+8])
		sz := binary.LittleEndian.Uint64(data[hdrOff+8 : hdrOff+16])
		if off > uint64(len(data)) || sz > uint64(len(data))-off {
			return nil, fmt.Errorf("%w: image section at hdr+%d exceeds file bounds", ErrInvalidArchive, hdrOff)
		}
		return data[off : off+sz], nil
	}

	fileTable, err := sliceSpan(80)
	if err != nil {
		return nil, err
	}
	if uint64(len(fileTable)) != uint64(fileCount)*pvfImgFileRecordSize {
		return nil, fmt.Errorf("%w: file table size mismatch", ErrInvalidArchive)
	}
	hashTable, err := sliceSpan(96)
	if err != nil {
		return nil, err
	}
	if uint64(len(hashTable)) != bucketCount*pvfImgHashBucketSize {
		return nil, fmt.Errorf("%w: hash table size mismatch", ErrInvalidArchive)
	}
	scanOrder, err := sliceSpan(112)
	if err != nil {
		return nil, err
	}
	if uint64(len(scanOrder)) != uint64(scanCount)*4 {
		return nil, fmt.Errorf("%w: scan order size mismatch", ErrInvalidArchive)
	}
	pathArena, err := sliceSpan(128)
	if err != nil {
		return nil, err
	}
	strA, err := sliceSpan(144)
	if err != nil {
		return nil, err
	}
	strW, err := sliceSpan(160)
	if err != nil {
		return nil, err
	}
	textArena, err := sliceSpan(176)
	if err != nil {
		return nil, err
	}
	rawSection, err := sliceSpan(192)
	if err != nil {
		return nil, err
	}
	groupTable, err := sliceSpan(208)
	if err != nil {
		return nil, err
	}
	if uint64(len(groupTable)) != uint64(groupCount)*pvfImgGroupRecordSize {
		return nil, fmt.Errorf("%w: group table size mismatch", ErrInvalidArchive)
	}

	return &mappedImage{
		path:        imgPath,
		data:        data,
		unmap:       unmap,
		format:      format,
		sourceSize:  sourceSize,
		sourceSHA:   sourceSHA,
		fileCount:   fileCount,
		groupCount:  groupCount,
		bucketCount: bucketCount,
		bucketMask:  bucketCount - 1,
		scanCount:   scanCount,
		fileTable:   fileTable,
		hashTable:   hashTable,
		scanOrder:   scanOrder,
		groupTable:  groupTable,
		pathArena:   pathArena,
		strA:        strA,
		strW:        strW,
		textArena:   textArena,
		rawSection:  rawSection,
	}, nil
}

func (m *mappedImage) Close() error {
	if m == nil {
		return nil
	}
	var err error
	m.closeOnce.Do(func() {
		if m.unmap != nil {
			err = m.unmap()
		}
		m.data = nil
	})
	return err
}

func zeroCopyString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func fnv1a64String(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

func (m *mappedImage) pathSlice(off, length uint32) []byte {
	if length == 0 {
		return nil
	}
	end := uint64(off) + uint64(length)
	if end > uint64(len(m.pathArena)) {
		return nil
	}
	return m.pathArena[off:end]
}

func (m *mappedImage) fileKeyBytes(idx int) []byte {
	if m == nil || idx < 0 || idx >= m.fileCount {
		return nil
	}
	base := idx * pvfImgFileRecordSize
	off := binary.LittleEndian.Uint32(m.fileTable[base+24 : base+28])
	length := binary.LittleEndian.Uint32(m.fileTable[base+28 : base+32])
	return m.pathSlice(off, length)
}

func (m *mappedImage) lookupKey(key string) int {
	if m == nil || key == "" {
		return -1
	}
	h := fnv1a64String(key)
	wantLen := uint32(len(key))
	slot := h & m.bucketMask
	for probe := uint64(0); probe < m.bucketCount; probe++ {
		boff := slot * pvfImgHashBucketSize
		fidx := binary.LittleEndian.Uint32(m.hashTable[boff+8 : boff+12])
		if fidx == pvfImgEmptyBucketIdx {
			return -1
		}
		if uint64(fidx) >= uint64(m.fileCount) {
			return -1
		}
		if binary.LittleEndian.Uint64(m.hashTable[boff:boff+8]) == h &&
			binary.LittleEndian.Uint32(m.hashTable[boff+12:boff+16]) == wantLen {
			cand := m.fileKeyBytes(int(fidx))
			if len(cand) == len(key) && zeroCopyString(cand) == key {
				return int(fidx)
			}
		}
		slot = (slot + 1) & m.bucketMask
	}
	return -1
}

func (m *mappedImage) lookupPath(relativePath string) int {
	return m.lookupKey(pathKey(relativePath))
}

func (m *mappedImage) fileAt(idx int) (File, bool) {
	if m == nil || idx < 0 || idx >= m.fileCount {
		return File{}, false
	}
	base := idx * pvfImgFileRecordSize
	rec := m.fileTable[base : base+pvfImgFileRecordSize]
	dirOff := binary.LittleEndian.Uint32(rec[0:4])
	dirLen := binary.LittleEndian.Uint32(rec[4:8])
	nameOff := binary.LittleEndian.Uint32(rec[8:12])
	nameLen := binary.LittleEndian.Uint32(rec[12:16])
	apOff := binary.LittleEndian.Uint32(rec[16:20])
	apLen := binary.LittleEndian.Uint32(rec[20:24])
	dataType := int(int32(binary.LittleEndian.Uint32(rec[44:48])))
	dataSize := int(int32(binary.LittleEndian.Uint32(rec[56:60])))
	return File{
		Index:       idx,
		Path:        zeroCopyString(m.pathSlice(dirOff, dirLen)),
		Name:        zeroCopyString(m.pathSlice(nameOff, nameLen)),
		ArchivePath: zeroCopyString(m.pathSlice(apOff, apLen)),
		DataType:    dataType,
		Size:        dataSize,
	}, true
}

func (m *mappedImage) fileText(idx int) (string, error) {
	if m == nil || idx < 0 || idx >= m.fileCount {
		return "", fmt.Errorf("%w: file index %d", ErrFileNotFound, idx)
	}
	base := idx * pvfImgFileRecordSize
	rec := m.fileTable[base : base+pvfImgFileRecordSize]
	tOff := binary.LittleEndian.Uint64(rec[32:40])
	tLen := uint64(binary.LittleEndian.Uint32(rec[40:44]))
	if tLen == 0 {
		return "", nil
	}
	if tOff > uint64(len(m.textArena)) || tLen > uint64(len(m.textArena))-tOff {
		return "", fmt.Errorf("%w: file %d text range invalid", ErrInvalidArchive, idx)
	}
	return zeroCopyString(m.textArena[tOff : tOff+tLen]), nil
}

func (m *mappedImage) fileItemMeta(idx int) (chunkIdx, dataOffset, dataSize, dataType int, ok bool) {
	if m == nil || idx < 0 || idx >= m.fileCount {
		return 0, 0, 0, 0, false
	}
	base := idx * pvfImgFileRecordSize
	rec := m.fileTable[base : base+pvfImgFileRecordSize]
	dataType = int(int32(binary.LittleEndian.Uint32(rec[44:48])))
	chunkIdx = int(int32(binary.LittleEndian.Uint32(rec[48:52])))
	dataOffset = int(int32(binary.LittleEndian.Uint32(rec[52:56])))
	dataSize = int(int32(binary.LittleEndian.Uint32(rec[56:60])))
	return chunkIdx, dataOffset, dataSize, dataType, true
}

func (m *mappedImage) decodeChunk(chunkIdx int) ([]byte, error) {
	if m == nil || chunkIdx < 0 || chunkIdx >= m.groupCount {
		return nil, fmt.Errorf("%w: chunk %d is out of range", ErrInvalidArchive, chunkIdx)
	}
	base := chunkIdx * pvfImgGroupRecordSize
	rec := m.groupTable[base : base+pvfImgGroupRecordSize]
	rawOff := binary.LittleEndian.Uint64(rec[0:8])
	compLen := uint64(binary.LittleEndian.Uint32(rec[8:12]))
	origLen := int(int32(binary.LittleEndian.Uint32(rec[12:16])))
	if rawOff > uint64(len(m.rawSection)) || compLen > uint64(len(m.rawSection))-rawOff {
		return nil, fmt.Errorf("%w: chunk %d raw range exceeds image", ErrInvalidArchive, chunkIdx)
	}
	plain, err := zlibBytes(m.rawSection[rawOff : rawOff+compLen])
	if err != nil {
		return nil, fmt.Errorf("%w: chunk %d decompress: %w", ErrInvalidArchive, chunkIdx, err)
	}
	if origLen >= 0 && origLen != len(plain) {
		return nil, fmt.Errorf("%w: chunk %d original size mismatch: want %d got %d", ErrInvalidArchive, chunkIdx, origLen, len(plain))
	}
	return plain, nil
}

func (m *mappedImage) scanTextPrefix(prefix string, visit func(archivePath string, text string) error) error {
	prefixKey := pathKey(prefix)
	prefixSlash := prefixKey + "/"
	for i := 0; i < m.scanCount; i++ {
		fidx := int(binary.LittleEndian.Uint32(m.scanOrder[i*4 : i*4+4]))
		if fidx < 0 || fidx >= m.fileCount {
			return fmt.Errorf("%w: invalid scan index %d", ErrInvalidArchive, fidx)
		}
		if prefixKey != "" {
			keyBytes := m.fileKeyBytes(fidx)
			keyStr := zeroCopyString(keyBytes)
			if keyStr != prefixKey && !strings.HasPrefix(keyStr, prefixSlash) {
				continue
			}
		}
		base := fidx * pvfImgFileRecordSize
		rec := m.fileTable[base : base+pvfImgFileRecordSize]
		apOff := binary.LittleEndian.Uint32(rec[16:20])
		apLen := binary.LittleEndian.Uint32(rec[20:24])
		ap := zeroCopyString(m.pathSlice(apOff, apLen))
		txt, err := m.fileText(fidx)
		if err != nil {
			return err
		}
		if err := visit(ap, txt); err != nil {
			return err
		}
	}
	return nil
}

// OpenImage 直接从预编译 PVFIMG01 只读镜像打开 Archive（主要用于验证工具与基准测试）。
func OpenImage(imgPath string) (*Archive, error) {
	img, err := openMappedImage(imgPath, 0, [32]byte{}, false)
	if err != nil {
		return nil, err
	}
	return archiveFromMappedImage(imgPath, img), nil
}

func tryLoadArchiveFromMappedImage(options Options) (*Archive, bool, error) {
	pvfPath := strings.TrimSpace(options.Path)
	if pvfPath == "" || pvfImageModeDisabled() {
		return nil, false, nil
	}
	candidates := make([]string, 0, 2)
	if explicit := strings.TrimSpace(os.Getenv(pvfImagePathEnv)); explicit != "" {
		candidates = append(candidates, explicit)
	}
	sidecar := pvfPath + ".img"
	if len(candidates) == 0 || candidates[0] != sidecar {
		candidates = append(candidates, sidecar)
	}
	var existing []string
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			existing = append(existing, c)
		}
	}
	if len(existing) == 0 {
		return nil, false, nil
	}
	maxBytes := options.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxBytes < 0 {
		return nil, false, fmt.Errorf("pvf max bytes must be positive")
	}
	srcSize, srcSHA, err := hashFileStreaming(pvfPath, maxBytes)
	if err != nil {
		return nil, false, err
	}
	for _, imgPath := range existing {
		img, err := openMappedImage(imgPath, srcSize, srcSHA, true)
		if err == nil {
			return archiveFromMappedImage(pvfPath, img), true, nil
		}
	}
	return nil, false, nil
}

func archiveFromMappedImage(pvfPath string, img *mappedImage) *Archive {
	return &Archive{
		snapshot: Snapshot{
			Path:     pvfPath,
			Size:     img.sourceSize,
			Checksum: hex.EncodeToString(img.sourceSHA[:]),
			LoadedAt: time.Now().UTC(),
		},
		format: img.format,
		img:    img,
		strA:   img.strA,
		strW:   img.strW,
	}
}

func (a *Archive) UsingMappedImage() bool {
	return a != nil && a.img != nil
}

func (a *Archive) Close() error {
	if a == nil || a.img == nil {
		return nil
	}
	return a.img.Close()
}

// ensureRawMaterialized 仅供离线修改/重打包（Repack* / PatchScriptString）调用：
// 当 Archive 通过只读 mmap 镜像打开时，按需从原 Script.pvf 物化原始字节与内部表，
// 保持线上只读运行路径始终零堆分配，同时 100% 兼容全部离线打包工具与单测。
func (a *Archive) ensureRawMaterialized() error {
	if a == nil {
		return fmt.Errorf("%w: archive is nil", ErrInvalidArchive)
	}
	if a.img == nil {
		return nil
	}
	a.materializeMu.Lock()
	defer a.materializeMu.Unlock()
	if len(a.data) > 0 {
		return nil
	}
	if strings.TrimSpace(a.snapshot.Path) == "" {
		return fmt.Errorf("%w: source pvf path unavailable for repack", ErrInvalidArchive)
	}
	raw, err := os.ReadFile(a.snapshot.Path)
	if err != nil {
		return fmt.Errorf("read source pvf for repack %q: %w", a.snapshot.Path, err)
	}
	tmp := &Archive{
		data:    raw,
		pathIdx: make(map[string]int),
	}
	if err := tmp.parse(); err != nil {
		return err
	}
	// 在解析完全成功后一次性填充原始布局与表字段，不清空 a.strA/a.strW 以保持并发只读安全。
	a.header = tmp.header
	a.bodyOff = tmp.bodyOff
	a.groups = tmp.groups
	a.items = tmp.items
	a.files = tmp.files
	a.pathIdx = tmp.pathIdx
	a.data = raw
	return nil
}
