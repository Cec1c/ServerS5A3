use std::collections::HashMap;
use std::env;
use std::fs::{self, File};
use std::io::{BufWriter, Read, Write};
use std::path::PathBuf;
use std::sync::Arc;
use std::thread;
use std::time::Instant;

use encoding_rs::GB18030;
use flate2::read::ZlibDecoder;
use sha2::{Digest, Sha256};

const HEADER_SIZE: usize = 0x30;
const FILE_ITEM_SIZE: usize = 0x18;
const GROUP_ITEM_SIZE: usize = 8;
const MAGIC_SIGNATURE: u32 = 0x69706B6E;

const IMG_MAGIC: &[u8; 8] = b"PVFIMG01";
const IMG_VERSION: u32 = 1;
const IMG_HEADER_SIZE: usize = 224;
const IMG_FILE_RECORD_SIZE: usize = 64;
const IMG_HASH_BUCKET_SIZE: usize = 16;
const IMG_GROUP_RECORD_SIZE: usize = 16;
const EMPTY_BUCKET_IDX: u32 = u32::MAX;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum ArchiveFormat {
    Nkpi = 1,
    ProtectedNkpi = 2,
}

#[derive(Clone, Copy, Debug)]
struct PvfHeader {
    file_count: usize,
    body_size: usize,
    group_count: usize,
    hash_size: usize,
    name_size: usize,
}

#[derive(Clone, Copy, Debug)]
struct FileItem {
    name_offset: i32,
    path_offset: i32,
    chunk_index: i32,
    data_offset: i32,
    data_size: i32,
    data_type: i32,
}

#[derive(Clone, Copy, Debug)]
struct GroupItem {
    compressed_size: i32,
    original_size: i32,
}

fn read_u32_le(b: &[u8], off: usize) -> u32 {
    u32::from_le_bytes([b[off], b[off + 1], b[off + 2], b[off + 3]])
}

fn read_i32_le(b: &[u8], off: usize) -> i32 {
    read_u32_le(b, off) as i32
}

fn decrypt_guard(buf: &mut [u8]) {
    if buf.len() < 28 {
        return;
    }
    for b in &mut buf[24..28] {
        *b ^= 0x55;
    }
}

fn decrypt_core(key: &str, buf: &mut [u8], magic: u32) {
    let k = key.as_bytes();
    if k.len() < 4 || buf.is_empty() {
        return;
    }
    let size = buf.len();
    let mut seed: u32 = 0x76826701u32
        .wrapping_mul(k[0] as u32)
        .wrapping_add(0x1C1u32.wrapping_mul(
            (k[3] as u32).wrapping_add(
                0x1C1u32.wrapping_mul((k[2] as u32).wrapping_add(0x1C1u32.wrapping_mul(k[1] as u32))),
            ),
        ));

    let quad_count = size >> 2;
    let tail = size - (quad_count << 2);
    for idx in 0..quad_count {
        let t1 = 0x343FDu32.wrapping_mul(seed).wrapping_add(magic);
        seed = 0x343FDu32.wrapping_mul(t1).wrapping_add(magic);
        let xor_key = ((seed >> 16) & 0xFFFF).wrapping_add(t1 & 0xFFFF0000);
        let off = idx << 2;
        let val = read_u32_le(buf, off) ^ xor_key;
        buf[off..off + 4].copy_from_slice(&val.to_le_bytes());
    }
    if tail > 0 {
        let t1 = 0x343FDu32.wrapping_mul(seed).wrapping_add(magic);
        let t2 = 0x343FDu32.wrapping_mul(t1).wrapping_add(magic);
        let final_key = (t1 & 0xFFFF0000).wrapping_add((t2 >> 16) & 0xFFFF);
        let kb = final_key.to_le_bytes();
        let start = size - tail;
        for idx in 0..tail {
            buf[start + idx] ^= kb[idx];
        }
    }
}

fn decrypt_protected_core(key: &str, buf: &mut [u8], magic: u32) {
    let words: Vec<u16> = key.encode_utf16().collect();
    if words.len() < 4 || buf.is_empty() {
        return;
    }
    let size = buf.len();
    let mut seed: u32 = 0x339E9711u32
        .wrapping_mul(words[0] as u32)
        .wrapping_add(0x393u32.wrapping_mul(
            (words[3] as u32).wrapping_add(
                0x393u32.wrapping_mul(
                    (words[2] as u32).wrapping_add(0x393u32.wrapping_mul(words[1] as u32)),
                ),
            ),
        ));

    let quad_count = size >> 2;
    let tail = size - (quad_count << 2);
    for idx in 0..quad_count {
        let t1 = 0x343FDu32.wrapping_mul(seed).wrapping_add(magic);
        seed = 0x343FDu32.wrapping_mul(t1).wrapping_add(magic);
        let xor_key = (t1 & 0xFFFF0000).wrapping_add(seed >> 16);
        let off = idx << 2;
        let val = read_u32_le(buf, off) ^ xor_key;
        buf[off..off + 4].copy_from_slice(&val.to_le_bytes());
    }
    if tail > 0 {
        let t1 = 0x343FDu32.wrapping_mul(seed).wrapping_add(magic);
        let t2 = 0x343FDu32.wrapping_mul(t1).wrapping_add(magic);
        let final_key = (t1 & 0xFFFF0000).wrapping_add(t2 >> 16);
        let kb = final_key.to_le_bytes();
        let start = size - tail;
        for idx in 0..tail {
            buf[start + idx] ^= kb[idx];
        }
    }
}

fn decrypt(key: &str, buf: &mut [u8]) {
    decrypt_core(key, buf, 0x269EC3);
}
fn decrypt2(key: &str, buf: &mut [u8]) {
    decrypt_core(key, buf, 0x269EC9);
}
fn decrypt_protected(key: &str, buf: &mut [u8]) {
    decrypt_protected_core(key, buf, 0x269EC3);
}
fn decrypt_pstring(key: &str, buf: &mut [u8]) {
    decrypt_protected_core(key, buf, 0x269EC9);
}

fn zlib_decompress(data: &[u8]) -> Result<Vec<u8>, String> {
    let mut dec = ZlibDecoder::new(data);
    let mut out = Vec::new();
    dec.read_to_end(&mut out)
        .map_err(|e| format!("zlib decompress failed: {e}"))?;
    Ok(out)
}

fn parse_header_sizes(h: &[u8]) -> Result<PvfHeader, String> {
    let fc = read_i32_le(h, 24);
    let bs = read_i32_le(h, 32);
    let gc = read_i32_le(h, 36);
    let hs = read_i32_le(h, 40);
    let ns = read_i32_le(h, 44);
    if fc < 0 || bs < 0 || gc < 0 || hs < 0 || ns < 0 {
        return Err("negative header size".into());
    }
    Ok(PvfHeader {
        file_count: fc as usize,
        body_size: bs as usize,
        group_count: gc as usize,
        hash_size: hs as usize,
        name_size: ns as usize,
    })
}

fn decrypt_string_buffer(data: &[u8], idx: &mut usize, key: &str, xor_const: u32) -> Vec<u8> {
    if *idx + 8 > data.len() {
        return Vec::new();
    }
    let cnt1 = read_u32_le(data, *idx);
    *idx += 8;
    let enc_size = (cnt1 ^ xor_const) as i32;
    if enc_size <= 0 || *idx + enc_size as usize > data.len() {
        return Vec::new();
    }
    let enc_size = enc_size as usize;
    let mut encrypted = data[*idx..*idx + enc_size].to_vec();
    *idx += enc_size;
    decrypt2(key, &mut encrypted);
    zlib_decompress(&encrypted).unwrap_or_default()
}

fn decrypt_pstring_buffer(
    data: &[u8],
    idx: &mut usize,
    key: &str,
    xor_const: u32,
) -> Result<Vec<u8>, String> {
    if *idx + 8 > data.len() {
        return Ok(Vec::new());
    }
    let encoded_size = read_u32_le(data, *idx);
    let encoded_orig = read_u32_le(data, *idx + 4);
    *idx += 8;
    let enc_size = (encoded_size ^ xor_const) as i32;
    if enc_size <= 0 || *idx + enc_size as usize > data.len() {
        return Err(format!("invalid protected string buffer size {enc_size}"));
    }
    let enc_size = enc_size as usize;
    let mut encrypted = data[*idx..*idx + enc_size].to_vec();
    *idx += enc_size;
    decrypt_pstring(key, &mut encrypted);
    let out = zlib_decompress(&encrypted)?;
    let want = (encoded_orig ^ (enc_size as u32)) as i32;
    if want >= 0 && want as usize != out.len() {
        return Err(format!(
            "protected string buffer size mismatch: want {want} got {}",
            out.len()
        ));
    }
    Ok(out)
}

fn decode_utf16le(data: &[u8]) -> String {
    if data.len() < 2 {
        return String::new();
    }
    let units: Vec<u16> = data
        .chunks_exact(2)
        .map(|c| u16::from_le_bytes([c[0], c[1]]))
        .collect();
    char::decode_utf16(units)
        .map(|r| r.unwrap_or('\u{FFFD}'))
        .collect()
}

fn read_utf8_string(buf: &[u8], start: usize) -> String {
    if start >= buf.len() {
        return String::new();
    }
    let Some(rel_end) = buf[start..].iter().position(|&b| b == 0) else {
        return String::new();
    };
    let raw = &buf[start..start + rel_end];
    if let Ok(s) = std::str::from_utf8(raw) {
        return s.to_string();
    }
    let (decoded, _, had_errors) = GB18030.decode(raw);
    if !had_errors {
        return decoded.into_owned();
    }
    // Match Go's simplifiedchinese.GB18030.NewDecoder().String(raw):
    // encoding_rs replaces invalid sequences with U+FFFD while Go errors and returns raw bytes.
    // However GB18030 is almost always valid; if invalid bytes occur, fall back cleanly.
    decoded.into_owned()
}

fn read_utf16_string(buf: &[u8], start: usize) -> String {
    if start >= buf.len() {
        return String::new();
    }
    let mut end = start;
    while end + 1 < buf.len() {
        if buf[end] == 0 && buf[end + 1] == 0 {
            break;
        }
        end += 2;
    }
    if end <= start {
        return String::new();
    }
    decode_utf16le(&buf[start..end])
}

fn resolve_string(str_a: &[u8], str_w: &[u8], magic_offset: i32) -> String {
    if magic_offset < 0 {
        return String::new();
    }
    let m = magic_offset as usize;
    if (m & 1) != 0 {
        read_utf16_string(str_w, (m >> 1) * 2)
    } else {
        read_utf8_string(str_a, m >> 1)
    }
}

/// Match Go's `path.Clean` for slash-separated relative paths.
fn go_path_clean(p: &str) -> String {
    if p.is_empty() {
        return ".".to_string();
    }
    let rooted = p.starts_with('/');
    let mut parts: Vec<&str> = Vec::new();
    for seg in p.split('/') {
        match seg {
            "" | "." => {}
            ".." => {
                if let Some(&last) = parts.last() {
                    if last != ".." {
                        parts.pop();
                    } else if !rooted {
                        parts.push("..");
                    }
                } else if !rooted {
                    parts.push("..");
                }
            }
            other => parts.push(other),
        }
    }
    let mut out = String::new();
    if rooted {
        out.push('/');
    }
    out.push_str(&parts.join("/"));
    if out.is_empty() {
        ".".to_string()
    } else {
        out
    }
}

fn normalize_path(value: &str) -> String {
    let mut s = value.replace('\\', "/");
    s = s.trim().to_string();
    let mut slice = s.as_str();
    while slice.starts_with("./") || slice.starts_with('/') {
        if let Some(rest) = slice.strip_prefix("./") {
            slice = rest;
        }
        if let Some(rest) = slice.strip_prefix('/') {
            slice = rest;
        }
    }
    if slice.is_empty() {
        return String::new();
    }
    let cleaned = go_path_clean(slice);
    let trimmed = cleaned.trim_end_matches('/');
    if trimmed == "." {
        String::new()
    } else {
        trimmed.to_string()
    }
}

fn join_archive_path(dir: &str, name: &str) -> String {
    if dir.trim().is_empty() {
        return normalize_path(name);
    }
    if name.trim().is_empty() {
        return normalize_path(dir);
    }
    let mut joined = String::with_capacity(dir.len() + 1 + name.len());
    joined.push_str(dir);
    joined.push('/');
    joined.push_str(name);
    normalize_path(&joined)
}

fn path_key(value: &str) -> String {
    normalize_path(value).to_lowercase()
}

/// FNV-1a 64-bit hash (must match Go implementation byte-for-byte).
fn fnv1a_64(bytes: &[u8]) -> u64 {
    let mut h: u64 = 14695981039346656037;
    for &b in bytes {
        h ^= b as u64;
        h = h.wrapping_mul(1099511628211);
    }
    h
}

/// Format f32 to "%.2f" matching Go's `fmt.Fprintf(&b, "%.2f ", float32)`
/// which converts to f64 with bitSize=32 or exact f32 decimal rounding (half-to-even).
fn format_go_f32_2(bits: u32, out: &mut String) {
    use std::fmt::Write as _;
    let f = f32::from_bits(bits);
    if f.is_nan() {
        out.push_str("NaN");
        return;
    }
    if f.is_infinite() {
        if f.is_sign_negative() {
            out.push_str("-Inf");
        } else {
            out.push_str("+Inf");
        }
        return;
    }
    let _ = write!(out, "{:.2}", f);
}

fn decode_script(raw: &[u8], str_a: &[u8], str_w: &[u8]) -> String {
    let line_count = raw.len() / 5;
    if line_count == 0 {
        return String::new();
    }
    let mut out = String::with_capacity(raw.len() * 2);
    use std::fmt::Write as _;
    for idx in 0..line_count {
        let off = idx * 5;
        let token_type = raw[off];
        let val_u32 = read_u32_le(raw, off + 1);
        let val_i32 = val_u32 as i32;
        match token_type {
            0 => {
                let _ = write!(out, "{} ", val_i32);
            }
            2 => {
                format_go_f32_2(val_u32, &mut out);
                out.push(' ');
            }
            3 => {
                out.push('\n');
                out.push_str(&resolve_string(str_a, str_w, val_i32));
                out.push('\n');
            }
            5 => {
                out.push_str("\n{5=``}");
            }
            6 => {
                out.push('`');
                out.push_str(&resolve_string(str_a, str_w, val_i32));
                out.push_str("` ");
            }
            7 => {
                out.push_str("\n{7=``}");
            }
            _ => {}
        }
    }
    out
}

fn decode_text(data_type: i32, raw: &[u8], str_a: &[u8], str_w: &[u8]) -> String {
    match data_type {
        1 => decode_script(raw, str_a, str_w),
        3 => decode_utf16le(raw),
        _ => String::new(),
    }
}

struct ParsedArchive {
    format: ArchiveFormat,
    source_size: u64,
    source_sha256: [u8; 32],
    body_off: usize,
    items: Vec<FileItem>,
    groups: Vec<GroupItem>,
    str_a: Vec<u8>,
    str_w: Vec<u8>,
}

fn parse_pvf(data: &[u8]) -> Result<ParsedArchive, String> {
    if data.len() < HEADER_SIZE {
        return Err("header too short".into());
    }
    let mut hasher = Sha256::new();
    hasher.update(data);
    let source_sha256: [u8; 32] = hasher.finalize().into();

    // Try NKPI first, then ProtectedNKPI (same order as Go Archive.parse)
    let (format, header) = {
        let mut h1 = data[..HEADER_SIZE].to_vec();
        decrypt_guard(&mut h1);
        decrypt("HeaD", &mut h1);
        if read_u32_le(&h1, 0) == MAGIC_SIGNATURE {
            (ArchiveFormat::Nkpi, parse_header_sizes(&h1)?)
        } else {
            let mut h2 = data[..HEADER_SIZE].to_vec();
            decrypt_protected("hEAd", &mut h2);
            if read_u32_le(&h2, 0) == MAGIC_SIGNATURE {
                (ArchiveFormat::ProtectedNkpi, parse_header_sizes(&h2)?)
            } else {
                return Err("unsupported archive format (bad magic)".into());
            }
        }
    };

    let mut pos = HEADER_SIZE;
    let table_offset = pos;
    let table_size = header
        .file_count
        .checked_mul(FILE_ITEM_SIZE)
        .ok_or("file table size overflow")?;
    pos += table_size;
    pos += header.hash_size;
    let name_offset = pos;
    pos += header.name_size;
    let group_offset = pos;
    let group_size = header
        .group_count
        .checked_mul(GROUP_ITEM_SIZE)
        .ok_or("group size overflow")?;
    pos += group_size;
    if pos > data.len() || header.body_size > data.len() - pos {
        return Err("section sizes exceed archive".into());
    }
    let body_off = pos;

    let name_bytes = &data[name_offset..name_offset + header.name_size];
    let (str_a, str_w) = if name_bytes.len() < 16 {
        (Vec::new(), Vec::new())
    } else if format == ArchiveFormat::ProtectedNkpi {
        let mut idx = 8usize;
        let a = decrypt_pstring_buffer(name_bytes, &mut idx, "StRa", 0xAA74472E)?;
        let w = decrypt_pstring_buffer(name_bytes, &mut idx, "StRw", 0x9A82F037)?;
        (a, w)
    } else {
        let mut idx = 8usize;
        let a = decrypt_string_buffer(name_bytes, &mut idx, "sTrA", 0xAA74472E);
        let w = decrypt_string_buffer(name_bytes, &mut idx, "sTrW", 0x9A82F037);
        (a, w)
    };

    let mut group_bytes = data[group_offset..group_offset + group_size].to_vec();
    if format == ArchiveFormat::ProtectedNkpi {
        decrypt_protected("grpi", &mut group_bytes);
    } else {
        decrypt("GRPI", &mut group_bytes);
    }
    let mut groups = Vec::with_capacity(header.group_count);
    for idx in 0..header.group_count {
        let off = idx * GROUP_ITEM_SIZE;
        let cs = read_i32_le(&group_bytes, off);
        let os = read_i32_le(&group_bytes, off + 4);
        if cs < 0 || os < 0 {
            return Err("negative group size".into());
        }
        groups.push(GroupItem {
            compressed_size: cs,
            original_size: os,
        });
    }

    let mut items = Vec::with_capacity(header.file_count);
    for idx in 0..header.file_count {
        let off = table_offset + idx * FILE_ITEM_SIZE;
        if off + FILE_ITEM_SIZE > data.len() {
            return Err("file table exceeds archive".into());
        }
        items.push(FileItem {
            name_offset: read_i32_le(data, off),
            path_offset: read_i32_le(data, off + 4),
            chunk_index: read_i32_le(data, off + 8),
            data_offset: read_i32_le(data, off + 12),
            data_size: read_i32_le(data, off + 16),
            data_type: read_i32_le(data, off + 20),
        });
    }

    Ok(ParsedArchive {
        format,
        source_size: data.len() as u64,
        source_sha256,
        body_off,
        items,
        groups,
        str_a,
        str_w,
    })
}

struct StringArena {
    buf: Vec<u8>,
    dedup: HashMap<String, (u32, u32)>,
}

impl StringArena {
    fn new() -> Self {
        Self {
            buf: Vec::with_capacity(16 * 1024 * 1024),
            dedup: HashMap::with_capacity(262_144),
        }
    }
    fn intern(&mut self, s: &str) -> (u32, u32) {
        if s.is_empty() {
            return (0, 0);
        }
        if let Some(&loc) = self.dedup.get(s) {
            return loc;
        }
        let off = self.buf.len() as u32;
        let len = s.len() as u32;
        self.buf.extend_from_slice(s.as_bytes());
        self.dedup.insert(s.to_string(), (off, len));
        (off, len)
    }
}

fn align8(n: u64) -> u64 {
    (n + 7) & !7
}

fn pad_to_8(w: &mut BufWriter<File>, pos: &mut u64) -> std::io::Result<()> {
    let aligned = align8(*pos);
    let pad = (aligned - *pos) as usize;
    if pad > 0 {
        let zeros = [0u8; 8];
        w.write_all(&zeros[..pad])?;
        *pos = aligned;
    }
    Ok(())
}

fn hex_string(bytes: &[u8]) -> String {
    let mut s = String::with_capacity(bytes.len() * 2);
    for &b in bytes {
        use std::fmt::Write as _;
        let _ = write!(s, "{:02x}", b);
    }
    s
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let args: Vec<String> = env::args().collect();
    if args.len() < 3 {
        eprintln!(
            "Usage: {} <input_Script.pvf> <output_Script.pvf.img> [--threads N]",
            args[0]
        );
        std::process::exit(2);
    }
    let input_path = PathBuf::from(&args[1]);
    let output_path = PathBuf::from(&args[2]);
    let mut threads = thread::available_parallelism().map(|n| n.get()).unwrap_or(4);
    let mut i = 3;
    while i < args.len() {
        if args[i] == "--threads" && i + 1 < args.len() {
            threads = args[i + 1].parse::<usize>().unwrap_or(threads).max(1);
            i += 2;
        } else {
            i += 1;
        }
    }

    let t0 = Instant::now();
    let raw_pvf = Arc::new(fs::read(&input_path)?);
    let parsed = Arc::new(parse_pvf(&raw_pvf)?);
    let t_parse = t0.elapsed();
    println!(
        "[pvf-imgc] parsed {:?}: format={:?} size={} sha256={} files={} groups={} strA={}B strW={}B ({:.2}ms)",
        input_path,
        parsed.format,
        parsed.source_size,
        hex_string(&parsed.source_sha256),
        parsed.items.len(),
        parsed.groups.len(),
        parsed.str_a.len(),
        parsed.str_w.len(),
        t_parse.as_secs_f64() * 1000.0
    );

    let file_count = parsed.items.len();
    let group_count = parsed.groups.len();

    // 1. Build path arena + hash table + group->file index map
    let t_idx0 = Instant::now();
    let mut path_arena = StringArena::new();
    let mut string_offset_cache: HashMap<i32, String> = HashMap::with_capacity(65536);

    struct FileMeta {
        dir: (u32, u32),
        name: (u32, u32),
        archive_path: (u32, u32),
        key: (u32, u32),
    }
    let mut metas = Vec::with_capacity(file_count);
    let mut files_by_chunk: Vec<Vec<usize>> = vec![Vec::new(); group_count];
    let mut scan_order: Vec<u32> = Vec::with_capacity(file_count);

    // Open-addressing hash table (power of 2 >= 2 * file_count)
    let bucket_count = (file_count.saturating_mul(2).max(16)).next_power_of_two();
    let bucket_mask = bucket_count - 1;
    let mut buckets: Vec<(u64, u32, u32)> = vec![(0, EMPTY_BUCKET_IDX, 0); bucket_count];
    let mut seen_keys: HashMap<String, usize> = HashMap::with_capacity(file_count);

    for (idx, item) in parsed.items.iter().enumerate() {
        let name = string_offset_cache
            .entry(item.name_offset)
            .or_insert_with(|| resolve_string(&parsed.str_a, &parsed.str_w, item.name_offset))
            .clone();
        let dir = string_offset_cache
            .entry(item.path_offset)
            .or_insert_with(|| resolve_string(&parsed.str_a, &parsed.str_w, item.path_offset))
            .clone();
        let archive_path = join_archive_path(&dir, &name);
        let key = if archive_path.is_empty() {
            String::new()
        } else {
            path_key(&archive_path)
        };
        let dir_loc = path_arena.intern(&dir);
        let name_loc = path_arena.intern(&name);
        let ap_loc = path_arena.intern(&archive_path);
        let key_loc = path_arena.intern(&key);

        if !key.is_empty() && !seen_keys.contains_key(&key) {
            seen_keys.insert(key.clone(), idx);
            let h = fnv1a_64(key.as_bytes());
            let mut slot = (h as usize) & bucket_mask;
            while buckets[slot].1 != EMPTY_BUCKET_IDX {
                slot = (slot + 1) & bucket_mask;
            }
            buckets[slot] = (h, idx as u32, key.len() as u32);
        }

        metas.push(FileMeta {
            dir: dir_loc,
            name: name_loc,
            archive_path: ap_loc,
            key: key_loc,
        });

        if item.chunk_index >= 0 && (item.chunk_index as usize) < group_count {
            files_by_chunk[item.chunk_index as usize].push(idx);
        }
    }

    // Build deterministic scan_order: groupIndex asc, then fileIndex asc (matches Go ScanTextPrefix)
    for chunk_files in &files_by_chunk {
        for &fidx in chunk_files {
            let dt = parsed.items[fidx].data_type;
            if dt == 1 || dt == 3 {
                scan_order.push(fidx as u32);
            }
        }
    }
    let t_idx = t_idx0.elapsed();
    println!(
        "[pvf-imgc] indexed paths: path_arena={:.2} MiB, buckets={}, scan_texts={} ({:.2}ms)",
        path_arena.buf.len() as f64 / 1048576.0,
        bucket_count,
        scan_order.len(),
        t_idx.as_secs_f64() * 1000.0
    );

    // 2. Parallel decrypt + decompress chunks & decode all type 1 / type 3 scripts
    let t_dec0 = Instant::now();
    struct ChunkResult {
        decrypted_zlib: Vec<u8>,
        orig_size: u32,
        texts: Vec<(usize, String)>,
    }

    let worker_count = threads.min(group_count.max(1));
    let files_by_chunk_ref = &files_by_chunk;
    let raw_pvf_ref = &raw_pvf;
    let parsed_ref = &parsed;

    let mut chunk_results: Vec<Option<ChunkResult>> = (0..group_count).map(|_| None).collect();

    thread::scope(|s| {
        let mut handles = Vec::with_capacity(worker_count);
        for wid in 0..worker_count {
            handles.push(s.spawn(move || -> Result<Vec<(usize, ChunkResult)>, String> {
                let mut local = Vec::new();
                let mut cid = wid;
                while cid < group_count {
                    let prev = if cid > 0 {
                        parsed_ref.groups[cid - 1].compressed_size
                    } else {
                        0
                    };
                    let curr = parsed_ref.groups[cid].compressed_size;
                    if curr <= prev {
                        return Err(format!("chunk {cid} compressed range invalid"));
                    }
                    let start = parsed_ref.body_off + prev as usize;
                    let size = (curr - prev) as usize;
                    if start + size > raw_pvf_ref.len() {
                        return Err(format!("chunk {cid} exceeds archive"));
                    }
                    let mut decrypted = raw_pvf_ref[start..start + size].to_vec();
                    match parsed_ref.format {
                        ArchiveFormat::ProtectedNkpi => decrypt_protected("bODy", &mut decrypted),
                        ArchiveFormat::Nkpi => decrypt("BodY", &mut decrypted),
                    }
                    let chunk_plain = zlib_decompress(&decrypted)?;
                    let want = parsed_ref.groups[cid].original_size;
                    if want >= 0 && want as usize != chunk_plain.len() {
                        return Err(format!(
                            "chunk {cid} original size mismatch: want {want} got {}",
                            chunk_plain.len()
                        ));
                    }
                    let fidxs = &files_by_chunk_ref[cid];
                    let mut texts = Vec::with_capacity(fidxs.len());
                    for &fidx in fidxs {
                        let item = parsed_ref.items[fidx];
                        if item.data_type != 1 && item.data_type != 3 {
                            continue;
                        }
                        if item.data_offset < 0
                            || item.data_size < 0
                            || (item.data_offset as usize) + (item.data_size as usize)
                                > chunk_plain.len()
                        {
                            return Err(format!("file {fidx} data range invalid in chunk {cid}"));
                        }
                        let slice = &chunk_plain[item.data_offset as usize
                            ..(item.data_offset as usize) + (item.data_size as usize)];
                        let text =
                            decode_text(item.data_type, slice, &parsed_ref.str_a, &parsed_ref.str_w);
                        texts.push((fidx, text));
                    }
                    local.push((
                        cid,
                        ChunkResult {
                            decrypted_zlib: decrypted,
                            orig_size: chunk_plain.len() as u32,
                            texts,
                        },
                    ));
                    cid += worker_count;
                }
                Ok(local)
            }));
        }
        for h in handles {
            let batch = h.join().expect("worker thread panicked").expect("decode chunk error");
            for (cid, res) in batch {
                chunk_results[cid] = Some(res);
            }
        }
    });
    let t_dec = t_dec0.elapsed();

    // 3. Assemble TextArena + GroupRawSection
    let mut text_locs: Vec<(u64, u32)> = vec![(0, 0); file_count];
    let mut total_text_bytes: u64 = 0;
    let mut total_raw_zlib_bytes: u64 = 0;
    for res in chunk_results.iter().flatten() {
        total_raw_zlib_bytes += res.decrypted_zlib.len() as u64;
        for (_, txt) in &res.texts {
            total_text_bytes += txt.len() as u64;
        }
    }
    println!(
        "[pvf-imgc] decoded {} chunks with {} threads in {:.2}ms: text_arena={:.2} MiB, decrypted_zlib_chunks={:.2} MiB",
        group_count,
        worker_count,
        t_dec.as_secs_f64() * 1000.0,
        total_text_bytes as f64 / 1048576.0,
        total_raw_zlib_bytes as f64 / 1048576.0
    );

    // Assign text offsets and raw chunk offsets
    let mut cur_text_off: u64 = 0;
    let mut group_records: Vec<(u64, u32, u32)> = Vec::with_capacity(group_count);
    let mut cur_raw_off: u64 = 0;
    for res in chunk_results.iter().flatten() {
        let comp_len = res.decrypted_zlib.len() as u32;
        group_records.push((cur_raw_off, comp_len, res.orig_size));
        cur_raw_off += comp_len as u64;
        for (fidx, txt) in &res.texts {
            let len = txt.len() as u32;
            text_locs[*fidx] = (cur_text_off, len);
            cur_text_off += len as u64;
        }
    }

    // 4. Compute exact section layout (all 8-byte aligned)
    let file_table_off = align8(IMG_HEADER_SIZE as u64);
    let file_table_size = (file_count as u64) * (IMG_FILE_RECORD_SIZE as u64);

    let hash_table_off = align8(file_table_off + file_table_size);
    let hash_table_size = (bucket_count as u64) * (IMG_HASH_BUCKET_SIZE as u64);

    let scan_order_off = align8(hash_table_off + hash_table_size);
    let scan_order_size = (scan_order.len() as u64) * 4;

    let group_table_off = align8(scan_order_off + scan_order_size);
    let group_table_size = (group_count as u64) * (IMG_GROUP_RECORD_SIZE as u64);

    let path_arena_off = align8(group_table_off + group_table_size);
    let path_arena_size = path_arena.buf.len() as u64;

    let str_a_off = align8(path_arena_off + path_arena_size);
    let str_a_size = parsed.str_a.len() as u64;

    let str_w_off = align8(str_a_off + str_a_size);
    let str_w_size = parsed.str_w.len() as u64;

    let text_arena_off = align8(str_w_off + str_w_size);
    let text_arena_size = total_text_bytes;

    let raw_section_off = align8(text_arena_off + text_arena_size);
    let raw_section_size = total_raw_zlib_bytes;

    // 5. Write output atomically (temp file -> rename)
    let t_wr0 = Instant::now();
    if let Some(parent) = output_path.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent)?;
        }
    }
    let tmp_path = output_path.with_extension("img.tmp");
    {
        let f = File::create(&tmp_path)?;
        let mut w = BufWriter::with_capacity(4 * 1024 * 1024, f);
        let mut pos: u64 = 0;

        // Write 224-byte header
        let mut hdr = [0u8; IMG_HEADER_SIZE];
        hdr[0..8].copy_from_slice(IMG_MAGIC);
        hdr[8..12].copy_from_slice(&IMG_VERSION.to_le_bytes());
        hdr[12..16].copy_from_slice(&3u32.to_le_bytes()); // flags: bit0=TextArena, bit1=DecryptedZlibRaw
        hdr[16..20].copy_from_slice(&(parsed.format as u32).to_le_bytes());
        hdr[24..32].copy_from_slice(&parsed.source_size.to_le_bytes());
        hdr[32..64].copy_from_slice(&parsed.source_sha256);
        hdr[64..68].copy_from_slice(&(file_count as u32).to_le_bytes());
        hdr[68..72].copy_from_slice(&(group_count as u32).to_le_bytes());
        hdr[72..76].copy_from_slice(&(bucket_count as u32).to_le_bytes());
        hdr[76..80].copy_from_slice(&(scan_order.len() as u32).to_le_bytes());

        let write_span = |buf: &mut [u8], off: usize, s_off: u64, s_len: u64| {
            buf[off..off + 8].copy_from_slice(&s_off.to_le_bytes());
            buf[off + 8..off + 16].copy_from_slice(&s_len.to_le_bytes());
        };
        write_span(&mut hdr, 80, file_table_off, file_table_size);
        write_span(&mut hdr, 96, hash_table_off, hash_table_size);
        write_span(&mut hdr, 112, scan_order_off, scan_order_size);
        write_span(&mut hdr, 128, path_arena_off, path_arena_size);
        write_span(&mut hdr, 144, str_a_off, str_a_size);
        write_span(&mut hdr, 160, str_w_off, str_w_size);
        write_span(&mut hdr, 176, text_arena_off, text_arena_size);
        write_span(&mut hdr, 192, raw_section_off, raw_section_size);
        write_span(&mut hdr, 208, group_table_off, group_table_size);

        w.write_all(&hdr)?;
        pos += IMG_HEADER_SIZE as u64;

        // FileTable
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, file_table_off);
        let mut rec = [0u8; IMG_FILE_RECORD_SIZE];
        for idx in 0..file_count {
            let m = &metas[idx];
            let it = &parsed.items[idx];
            let (t_off, t_len) = text_locs[idx];
            rec[0..4].copy_from_slice(&m.dir.0.to_le_bytes());
            rec[4..8].copy_from_slice(&m.dir.1.to_le_bytes());
            rec[8..12].copy_from_slice(&m.name.0.to_le_bytes());
            rec[12..16].copy_from_slice(&m.name.1.to_le_bytes());
            rec[16..20].copy_from_slice(&m.archive_path.0.to_le_bytes());
            rec[20..24].copy_from_slice(&m.archive_path.1.to_le_bytes());
            rec[24..28].copy_from_slice(&m.key.0.to_le_bytes());
            rec[28..32].copy_from_slice(&m.key.1.to_le_bytes());
            rec[32..40].copy_from_slice(&t_off.to_le_bytes());
            rec[40..44].copy_from_slice(&t_len.to_le_bytes());
            rec[44..48].copy_from_slice(&(it.data_type as u32).to_le_bytes());
            rec[48..52].copy_from_slice(&(it.chunk_index as u32).to_le_bytes());
            rec[52..56].copy_from_slice(&(it.data_offset as u32).to_le_bytes());
            rec[56..60].copy_from_slice(&(it.data_size as u32).to_le_bytes());
            rec[60..64].copy_from_slice(&0u32.to_le_bytes());
            w.write_all(&rec)?;
        }
        pos += file_table_size;

        // HashTable
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, hash_table_off);
        let mut bbuf = [0u8; IMG_HASH_BUCKET_SIZE];
        for &(h, fidx, klen) in &buckets {
            bbuf[0..8].copy_from_slice(&h.to_le_bytes());
            bbuf[8..12].copy_from_slice(&fidx.to_le_bytes());
            bbuf[12..16].copy_from_slice(&klen.to_le_bytes());
            w.write_all(&bbuf)?;
        }
        pos += hash_table_size;

        // ScanOrder
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, scan_order_off);
        for &fidx in &scan_order {
            w.write_all(&fidx.to_le_bytes())?;
        }
        pos += scan_order_size;

        // GroupTable
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, group_table_off);
        let mut gbuf = [0u8; IMG_GROUP_RECORD_SIZE];
        for &(raw_off, comp_len, orig_len) in &group_records {
            gbuf[0..8].copy_from_slice(&raw_off.to_le_bytes());
            gbuf[8..12].copy_from_slice(&comp_len.to_le_bytes());
            gbuf[12..16].copy_from_slice(&orig_len.to_le_bytes());
            w.write_all(&gbuf)?;
        }
        pos += group_table_size;

        // PathArena
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, path_arena_off);
        w.write_all(&path_arena.buf)?;
        pos += path_arena_size;

        // StrA
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, str_a_off);
        w.write_all(&parsed.str_a)?;
        pos += str_a_size;

        // StrW
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, str_w_off);
        w.write_all(&parsed.str_w)?;
        pos += str_w_size;

        // TextArena
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, text_arena_off);
        for res in chunk_results.iter().flatten() {
            for (_, txt) in &res.texts {
                w.write_all(txt.as_bytes())?;
            }
        }
        pos += text_arena_size;

        // RawSection (decrypted zlib chunks)
        pad_to_8(&mut w, &mut pos)?;
        debug_assert_eq!(pos, raw_section_off);
        for res in chunk_results.iter().flatten() {
            w.write_all(&res.decrypted_zlib)?;
        }
        pos += raw_section_size;
        pad_to_8(&mut w, &mut pos)?;
        w.flush()?;
    }
    if output_path.exists() {
        fs::remove_file(&output_path)?;
    }
    fs::rename(&tmp_path, &output_path)?;

    let out_size = fs::metadata(&output_path)?.len();
    println!(
        "[pvf-imgc] wrote {:?} ({:.2} MiB) in {:.2}ms (total {:.2}ms)",
        output_path,
        out_size as f64 / 1048576.0,
        t_wr0.elapsed().as_secs_f64() * 1000.0,
        t0.elapsed().as_secs_f64() * 1000.0
    );
    Ok(())
}
