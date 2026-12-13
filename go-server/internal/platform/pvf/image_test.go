package pvf

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func buildSyntheticPVFImage(t *testing.T, sourceBytes []byte, format uint32, files []struct {
	dir, name, text string
	raw             []byte
	dataType        int32
}) []byte {
	t.Helper()
	sum := sha256.Sum256(sourceBytes)
	var pathArena bytes.Buffer
	intern := func(s string) (uint32, uint32) {
		if s == "" {
			return 0, 0
		}
		off := uint32(pathArena.Len())
		pathArena.WriteString(s)
		return off, uint32(len(s))
	}

	var chunkPlain bytes.Buffer
	var textArena bytes.Buffer
	type recMeta struct {
		dirOff, dirLen   uint32
		nameOff, nameLen uint32
		apOff, apLen     uint32
		keyOff, keyLen   uint32
		tOff             uint64
		tLen             uint32
		dType            uint32
		rawOff, rawLen   uint32
		key              string
	}
	metas := make([]recMeta, len(files))
	var scanOrder []uint32
	for i, f := range files {
		ap := joinArchivePath(f.dir, f.name)
		key := pathKey(ap)
		dOff, dLen := intern(f.dir)
		nOff, nLen := intern(f.name)
		aOff, aLen := intern(ap)
		kOff, kLen := intern(key)
		tOff := uint64(textArena.Len())
		textArena.WriteString(f.text)
		rOff := uint32(chunkPlain.Len())
		chunkPlain.Write(f.raw)
		metas[i] = recMeta{
			dirOff: dOff, dirLen: dLen,
			nameOff: nOff, nameLen: nLen,
			apOff: aOff, apLen: aLen,
			keyOff: kOff, keyLen: kLen,
			tOff: tOff, tLen: uint32(len(f.text)),
			dType:  uint32(f.dataType),
			rawOff: rOff, rawLen: uint32(len(f.raw)),
			key: key,
		}
		if f.dataType == 1 || f.dataType == 3 {
			scanOrder = append(scanOrder, uint32(i))
		}
	}
	compChunk, err := compressZlib(chunkPlain.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	bucketCount := uint64(16)
	for bucketCount < uint64(len(files)*2) {
		bucketCount <<= 1
	}
	buckets := make([]byte, bucketCount*pvfImgHashBucketSize)
	for i := uint64(0); i < bucketCount; i++ {
		binary.LittleEndian.PutUint32(buckets[i*16+8:i*16+12], pvfImgEmptyBucketIdx)
	}
	for i, m := range metas {
		if m.key == "" {
			continue
		}
		h := fnv1a64String(m.key)
		slot := h & (bucketCount - 1)
		for binary.LittleEndian.Uint32(buckets[slot*16+8:slot*16+12]) != pvfImgEmptyBucketIdx {
			slot = (slot + 1) & (bucketCount - 1)
		}
		binary.LittleEndian.PutUint64(buckets[slot*16:slot*16+8], h)
		binary.LittleEndian.PutUint32(buckets[slot*16+8:slot*16+12], uint32(i))
		binary.LittleEndian.PutUint32(buckets[slot*16+12:slot*16+16], uint32(len(m.key)))
	}

	align8 := func(n uint64) uint64 { return (n + 7) &^ 7 }
	ftOff := align8(pvfImgHeaderSize)
	ftSz := uint64(len(files) * pvfImgFileRecordSize)
	htOff := align8(ftOff + ftSz)
	htSz := uint64(len(buckets))
	soOff := align8(htOff + htSz)
	soSz := uint64(len(scanOrder) * 4)
	gtOff := align8(soOff + soSz)
	gtSz := uint64(pvfImgGroupRecordSize)
	paOff := align8(gtOff + gtSz)
	paSz := uint64(pathArena.Len())
	strA := []byte("hello\x00world\x00")
	saOff := align8(paOff + paSz)
	saSz := uint64(len(strA))
	strW := []byte{'A', 0, 'B', 0, 0, 0}
	swOff := align8(saOff + saSz)
	swSz := uint64(len(strW))
	taOff := align8(swOff + swSz)
	taSz := uint64(textArena.Len())
	rsOff := align8(taOff + taSz)
	rsSz := uint64(len(compChunk))
	total := align8(rsOff + rsSz)

	out := make([]byte, total)
	copy(out[0:8], pvfImgMagic)
	binary.LittleEndian.PutUint32(out[8:12], pvfImgVersion)
	binary.LittleEndian.PutUint32(out[12:16], 3)
	binary.LittleEndian.PutUint32(out[16:20], format)
	binary.LittleEndian.PutUint64(out[24:32], uint64(len(sourceBytes)))
	copy(out[32:64], sum[:])
	binary.LittleEndian.PutUint32(out[64:68], uint32(len(files)))
	binary.LittleEndian.PutUint32(out[68:72], 1)
	binary.LittleEndian.PutUint32(out[72:76], uint32(bucketCount))
	binary.LittleEndian.PutUint32(out[76:80], uint32(len(scanOrder)))
	putSpan := func(off int, sOff, sSz uint64) {
		binary.LittleEndian.PutUint64(out[off:off+8], sOff)
		binary.LittleEndian.PutUint64(out[off+8:off+16], sSz)
	}
	putSpan(80, ftOff, ftSz)
	putSpan(96, htOff, htSz)
	putSpan(112, soOff, soSz)
	putSpan(128, paOff, paSz)
	putSpan(144, saOff, saSz)
	putSpan(160, swOff, swSz)
	putSpan(176, taOff, taSz)
	putSpan(192, rsOff, rsSz)
	putSpan(208, gtOff, gtSz)

	for i, m := range metas {
		rec := out[ftOff+uint64(i*pvfImgFileRecordSize):]
		binary.LittleEndian.PutUint32(rec[0:4], m.dirOff)
		binary.LittleEndian.PutUint32(rec[4:8], m.dirLen)
		binary.LittleEndian.PutUint32(rec[8:12], m.nameOff)
		binary.LittleEndian.PutUint32(rec[12:16], m.nameLen)
		binary.LittleEndian.PutUint32(rec[16:20], m.apOff)
		binary.LittleEndian.PutUint32(rec[20:24], m.apLen)
		binary.LittleEndian.PutUint32(rec[24:28], m.keyOff)
		binary.LittleEndian.PutUint32(rec[28:32], m.keyLen)
		binary.LittleEndian.PutUint64(rec[32:40], m.tOff)
		binary.LittleEndian.PutUint32(rec[40:44], m.tLen)
		binary.LittleEndian.PutUint32(rec[44:48], m.dType)
		binary.LittleEndian.PutUint32(rec[48:52], 0)
		binary.LittleEndian.PutUint32(rec[52:56], m.rawOff)
		binary.LittleEndian.PutUint32(rec[56:60], m.rawLen)
	}
	copy(out[htOff:], buckets)
	for i, fidx := range scanOrder {
		binary.LittleEndian.PutUint32(out[soOff+uint64(i*4):], fidx)
	}
	binary.LittleEndian.PutUint64(out[gtOff:gtOff+8], 0)
	binary.LittleEndian.PutUint32(out[gtOff+8:gtOff+12], uint32(len(compChunk)))
	binary.LittleEndian.PutUint32(out[gtOff+12:gtOff+16], uint32(chunkPlain.Len()))
	copy(out[paOff:], pathArena.Bytes())
	copy(out[saOff:], strA)
	copy(out[swOff:], strW)
	copy(out[taOff:], textArena.Bytes())
	copy(out[rsOff:], compChunk)
	return out
}

func TestMappedImageSyntheticRoundTripAndFallback(t *testing.T) {
	t.Setenv(pvfImagePathEnv, "")
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "Script.pvf")
	imgPath := srcPath + ".img"
	sourceBytes := []byte("synthetic-pvf-bytes-for-checksum-binding")
	if err := os.WriteFile(srcPath, sourceBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	imgBytes := buildSyntheticPVFImage(t, sourceBytes, 2, []struct {
		dir, name, text string
		raw             []byte
		dataType        int32
	}{
		{dir: "equipment/weapon", name: "sword.equ", text: "\n[name]\n`Sword` ", raw: []byte{1, 2, 3, 4}, dataType: 1},
		{dir: "etc", name: "hello.etc", text: "Hello World", raw: []byte{5, 6}, dataType: 3},
	})
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	ar, err := LoadArchive(Options{Path: srcPath})
	if err != nil {
		t.Fatal(err)
	}
	defer ar.Close()

	if !ar.UsingMappedImage() || !ar.Snapshot().ImageBacked {
		t.Fatal("expected archive to load via zero-copy mapped image")
	}
	if ar.FileCount() != 2 || ar.Format() != FormatProtectedNKPI {
		t.Fatalf("unexpected meta count=%d format=%s", ar.FileCount(), ar.Format())
	}
	f, ok := ar.FindFile("Equipment\\Weapon\\SWORD.EQU")
	if !ok || f.ArchivePath != "equipment/weapon/sword.equ" || f.Size != 4 {
		t.Fatalf("FindFile mismatch: %+v ok=%v", f, ok)
	}
	txt, err := ar.ReadText("equipment/weapon/sword.equ")
	if err != nil || txt != "\n[name]\n`Sword` " {
		t.Fatalf("ReadText mismatch: %q err=%v", txt, err)
	}
	raw, err := ar.ReadRaw("equipment/weapon/sword.equ")
	if err != nil || !bytes.Equal(raw, []byte{1, 2, 3, 4}) {
		t.Fatalf("ReadRaw mismatch: %x err=%v", raw, err)
	}
	if s := ar.ResolveString(0); s != "hello" {
		t.Fatalf("ResolveString(0) = %q, want hello", s)
	}
	if s := ar.ResolveString(1); s != "AB" {
		t.Fatalf("ResolveString(1) = %q, want AB", s)
	}

	var scanned []string
	if err := ar.ScanTextPrefix("equipment", func(ap, text string) error {
		scanned = append(scanned, ap+"="+text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(scanned) != 1 || scanned[0] != "equipment/weapon/sword.equ=\n[name]\n`Sword` " {
		t.Fatalf("ScanTextPrefix mismatch: %+v", scanned)
	}

	// Verify checksum mismatch safely falls back (rejects mismatched image).
	if err := os.WriteFile(srcPath, []byte("changed-pvf-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := tryLoadArchiveFromMappedImage(Options{Path: srcPath}); err != nil || ok {
		t.Fatalf("expected checksum mismatch to decline mapped image, ok=%v err=%v", ok, err)
	}
}

func TestMappedImageCorruptBucketOutOfBoundsDoesNotPanic(t *testing.T) {
	imgBytes := buildSyntheticPVFImage(t, []byte("corrupt-test"), 2, []struct {
		dir, name, text string
		raw             []byte
		dataType        int32
	}{
		{dir: "etc", name: "a.etc", text: "A", raw: []byte{1}, dataType: 3},
	})
	img, err := parseMappedImage("synthetic.img", imgBytes, func() error { return nil }, 0, [32]byte{}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the bucket pointing to etc/a.etc with an out-of-bounds file index (99999).
	key := "etc/a.etc"
	h := fnv1a64String(key)
	slot := h & img.bucketMask
	boff := slot * pvfImgHashBucketSize
	binary.LittleEndian.PutUint32(img.hashTable[boff+8:boff+12], 99999)
	if idx := img.lookupKey(key); idx != -1 {
		t.Fatalf("expected -1 for out-of-bounds bucket index, got %d", idx)
	}
	if got := img.fileKeyBytes(99999); got != nil {
		t.Fatalf("expected nil from out-of-bounds fileKeyBytes, got %v", got)
	}
}

func TestRealPVFMappedImageExactEquivalence(t *testing.T) {
	pvfPath := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if pvfPath == "" {
		t.Skip("DNFBRIDGE_REAL_PVF_SMOKE not set")
	}
	imgPath := resolvePVFImagePath(pvfPath)
	if imgPath == "" {
		t.Skip("PVF image disabled")
	}
	if _, err := os.Stat(imgPath); err != nil {
		t.Skipf("no compiled sidecar image at %s", imgPath)
	}

	runtime.GC()
	var mBefore, mImg, mRaw runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	tImg0 := time.Now()
	imgArchive, err := LoadArchive(Options{Path: pvfPath})
	if err != nil {
		t.Fatalf("LoadArchive(img): %v", err)
	}
	defer imgArchive.Close()
	tImgOpen := time.Since(tImg0)
	if !imgArchive.UsingMappedImage() {
		t.Fatalf("expected mapped image to be active for %s (img=%s)", pvfPath, imgPath)
	}
	runtime.GC()
	runtime.ReadMemStats(&mImg)

	t.Setenv(pvfImageModeEnv, "off")
	tRaw0 := time.Now()
	rawArchive, err := LoadArchive(Options{Path: pvfPath})
	if err != nil {
		t.Fatalf("LoadArchive(raw): %v", err)
	}
	tRawOpen := time.Since(tRaw0)
	if rawArchive.UsingMappedImage() {
		t.Fatal("expected DNFBRIDGE_PVF_IMAGE=off to disable mapped image")
	}
	runtime.GC()
	runtime.ReadMemStats(&mRaw)

	t.Logf("Open timing: mapped_image=%v vs raw_pvf=%v | HeapAlloc: mapped_image=%.2f MiB (objs=%d) vs raw_pvf=%.2f MiB (objs=%d)",
		tImgOpen, tRawOpen,
		float64(mImg.HeapAlloc)/1048576.0, mImg.HeapObjects,
		float64(mRaw.HeapAlloc)/1048576.0, mRaw.HeapObjects,
	)

	if imgArchive.FileCount() != rawArchive.FileCount() {
		t.Fatalf("FileCount mismatch: img=%d raw=%d", imgArchive.FileCount(), rawArchive.FileCount())
	}
	if imgArchive.Format() != rawArchive.Format() {
		t.Fatalf("Format mismatch: img=%s raw=%s", imgArchive.Format(), rawArchive.Format())
	}
	if imgArchive.Snapshot().Checksum != rawArchive.Snapshot().Checksum {
		t.Fatalf("Checksum mismatch: img=%s raw=%s", imgArchive.Snapshot().Checksum, rawArchive.Snapshot().Checksum)
	}

	// Verify key lists + sampled files across the entire archive (every 200th file + critical lists).
	criticalPaths := []string{
		"equipment/equipment.lst",
		"stackable/stackable.lst",
		"monster/monster.lst",
		"dungeon/dungeon.lst",
		"etc/hellparty.etc",
		"n_quest/quest.lst",
	}
	for _, p := range criticalPaths {
		fImg, okImg := imgArchive.FindFile(p)
		fRaw, okRaw := rawArchive.FindFile(p)
		if okImg != okRaw {
			t.Fatalf("FindFile(%s) presence mismatch: img=%v raw=%v", p, okImg, okRaw)
		}
		if !okRaw {
			continue
		}
		if fImg != fRaw {
			t.Fatalf("FindFile(%s) meta mismatch:\n img=%+v\n raw=%+v", p, fImg, fRaw)
		}
		txtImg, errImg := imgArchive.ReadText(p)
		txtRaw, errRaw := rawArchive.ReadText(p)
		if (errImg == nil) != (errRaw == nil) || txtImg != txtRaw {
			t.Fatalf("ReadText(%s) mismatch: errImg=%v errRaw=%v lenImg=%d lenRaw=%d", p, errImg, errRaw, len(txtImg), len(txtRaw))
		}
		rawImg, errImg := imgArchive.ReadRaw(p)
		rawRaw, errRaw := rawArchive.ReadRaw(p)
		if (errImg == nil) != (errRaw == nil) || !bytes.Equal(rawImg, rawRaw) {
			t.Fatalf("ReadRaw(%s) mismatch: errImg=%v errRaw=%v lenImg=%d lenRaw=%d", p, errImg, errRaw, len(rawImg), len(rawRaw))
		}
	}

	// Strided check across all 1.17M files (every 500th file -> ~2,340 files across all directories & types)
	checked := 0
	mismatches := 0
	for idx := 0; idx < rawArchive.FileCount(); idx += 500 {
		txtImg, errImg := imgArchive.FileText(idx)
		txtRaw, errRaw := rawArchive.FileText(idx)
		if (errImg == nil) != (errRaw == nil) || txtImg != txtRaw {
			mismatches++
			if mismatches <= 5 {
				f, _ := imgArchive.img.fileAt(idx)
				t.Errorf("FileText(%d %s) mismatch: lenImg=%d lenRaw=%d", idx, f.ArchivePath, len(txtImg), len(txtRaw))
			}
		}
		checked++
	}
	if mismatches > 0 {
		t.Fatalf("FileText strided check found %d/%d mismatches", mismatches, checked)
	}
	t.Logf("Strided byte-exact text check passed: %d/%d files matched 100%%", checked, checked)

	// Benchmark ScanTextPrefix("monster") speed comparison
	tScanImg0 := time.Now()
	imgMonCount := 0
	var imgMonBytes int64
	if err := imgArchive.ScanTextPrefix("monster", func(ap, text string) error {
		imgMonCount++
		imgMonBytes += int64(len(text))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tScanImg := time.Since(tScanImg0)

	tScanRaw0 := time.Now()
	rawMonCount := 0
	var rawMonBytes int64
	if err := rawArchive.ScanTextPrefix("monster", func(ap, text string) error {
		rawMonCount++
		rawMonBytes += int64(len(text))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tScanRaw := time.Since(tScanRaw0)
	if imgMonCount != rawMonCount || imgMonBytes != rawMonBytes {
		t.Fatalf("ScanTextPrefix(monster) mismatch: img=(%d,%dB) raw=(%d,%dB)", imgMonCount, imgMonBytes, rawMonCount, rawMonBytes)
	}
	t.Logf("ScanTextPrefix(monster) exact match (%d files, %.2f MiB): mapped_image=%v vs raw_pvf=%v",
		imgMonCount, float64(imgMonBytes)/1048576.0, tScanImg, tScanRaw)
}
