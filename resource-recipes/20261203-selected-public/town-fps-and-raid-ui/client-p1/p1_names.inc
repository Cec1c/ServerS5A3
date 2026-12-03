// x86 MSVC 14.44, /nodefaultlib. Include once in the patch translation unit.
// Baseline c8e15394b38a18319911e3da3e451b697fd35a8a71a396c2f158092ddfb32e65.
// 026B945B and 026BA1C8 format UTF-16 into 0x80-byte buffers. The renderer
// at canvas vslot +78 (038BE550) measures first, then 03811940 tail-calls
// font vslot +60 (038F74D0). An inner width pass and a draw pass both query
// 038F6600. Keep both native measurements on misses, and all formatter/profiling/blit calls.
//
// 038F6640: u16 char->record table at font+94, FFFF means unmaterialized.
// 038F6620: width byte at +20094; zero prevents lookup, FF has special advance.
// [font+84,+88) contains FOUR-byte records: u8 page, padding, u16 base cell.
// 038F6839/6840 allocate pairs of cells, 038F7653 selects cell+1 for outline.
// Pages are 128x128; +30/+31 are cell dimensions, +34/+38 are render scales.
// +300A0/+300A4 bound the current texture pointer array. The native factory
// requests internal kind 15h. 038F6B0D gates the CPU pass on that kind, uses
// pitch/2 and 16-bit A4R4G4B4 words (alpha >>12; F000 | intensity*111h).
// This describes the observed atlas path, not every GPU surface format.
//
// 038F66D7..66E6 can reset at 50 pages. 038F6150 releases textures, clears
// the records, and fills all 0x20000 index bytes with FF. 038F67CD..680B
// replaces an unavailable texture; vector growth at 038F6D97 can move records.
// Cache keys use text, scalar font identity, tint and outline flag. Snapshots hold slot
// numbers only. On hits, re-read the current index, width and vector bounds;
// native draw resolves the live record and page even after a callback/reset.
// No framebuffer, native string, scene, font, glyph, or texture is retained.
#pragma once
#if !defined(_M_IX86)
#error p1_names requires the 32-bit MSVC target
#endif

namespace p1_names_detail {
typedef unsigned char Byte;
typedef unsigned short Unit;
typedef unsigned int Word;

enum { MaxUnits = 63, Capacity = 256, Buckets = 512 };
struct Glyph { Unit unit, slot; };
struct Sequence { Word length; Glyph glyph[MaxUnits]; };
struct Entry {
    Sequence seq;
    Word fontId, tint, outline, hash, chain, prev, next;
};
struct Pool {
    Word used, bucket[Buckets];
    Entry entries[Capacity + 1]; // entry zero anchors the doubly-linked LRU
};
static_assert(sizeof(Sequence) == 0x100, "stack snapshot ABI");

template <typename T> static __forceinline T field(const void* base, int offset) {
    return *reinterpret_cast<const T*>(static_cast<const Byte*>(base) + offset);
}

// Only return PCs of +78 calls drawing the two local name buffers, including
// the foreground-only branches. 026B9430 itself lies inside an immediate.
static bool nameCaller(Word pc) {
    switch (pc) {
    case 0x026B9836: case 0x026B9856: case 0x026B9875: case 0x026B9895: case 0x026B98BA:
    case 0x026B98FD: case 0x026B991C: case 0x026B993C: case 0x026B995B: case 0x026B9980:
    case 0x026B9FB0: case 0x026B9FD0: case 0x026B9FEF: case 0x026BA00F: case 0x026BA03A:
    case 0x026BA081: case 0x026BA0A0: case 0x026BA0C0: case 0x026BA0DF: case 0x026BA10A:
    case 0x026BA240: case 0x026BA260: case 0x026BA282: case 0x026BA2A2: case 0x026BA2C2:
        return true;
    }
    return false;
}

static bool stableDraw(const Byte* canvasFrame, const Byte* font, Word tint, Word outline) {
    if (!nameCaller(field<Word>(canvasFrame, 4))) return false;
    const Byte* canvas = field<const Byte*>(canvasFrame, -0x78);
    const Byte* style = field<const Byte*>(canvas, 0x58);
    if (style != reinterpret_cast<const Byte*>(0x056CBFAC) ||
        field<Word>(canvas, 0) != 0x04D5ABAC || field<Word>(font, 0) != 0x04D6131C ||
        field<Word>(font, 0x34) != 0x3F800000 || field<Word>(font, 0x38) != 0x3F800000 ||
        field<const Byte*>(style, 8) != font || (field<Word>(style, 0) & 0xFFFF00FF) != 0xFFFF0000 ||
        field<Word>(style, 4) != 1 || field<Byte>(style, 0xC) ||
        field<Byte>(style, 0x18) || field<Word>(style, 0x1C) ||
        outline > 1 || outline != field<Byte>(style, 1)) return false;
    // Fixed outline and fixed foreground colors only. Animated/alpha colors,
    // extra strokes, decorations, wrapping, alignment and alternate vtables
    // take the native path. RGB tint is submitted by the original renderer.
    switch (tint) {
    case 0xFF000000: case 0xFFFFFFFF: case 0xFFB3B3B3:
    case 0xFFFFE700: case 0xFF0014FF: case 0xFF64DCFA:
        return true;
    }
    return false;
}

static bool tryLock() {
    unsigned char acquired;
    __asm {
        lock bts dword ptr ds:[072FCF98h], 0
        setnc acquired
    }
    return acquired != 0;
}

static void unlock() {
    __asm { lock btr dword ptr ds:[072FCF98h], 0 }
}

static Pool* poolUnderLock() {
    Pool*& owned = *reinterpret_cast<Pool**>(0x072FCF9C);
    if (!owned) {
        // Only this owned, bounded table lives across draws. Zero is the
        // empty list/bucket sentinel; allocation failure leaves a retryable root.
        typedef void* (__stdcall *GetHeap)();
        typedef void* (__stdcall *Allocate)(void*, Word, Word);
        GetHeap getHeap = *reinterpret_cast<GetHeap*>(0x06E85B34);
        Allocate allocate = *reinterpret_cast<Allocate*>(0x06E85968);
        void* heap = getHeap();
        if (heap) owned = static_cast<Pool*>(allocate(heap, 8, sizeof(Pool)));
    }
    return owned;
}

static bool sameText(const Sequence& line, const Unit* text, Word n) {
    if (line.length != n) return false;
    for (Word i = 0; i < n; ++i)
        if (line.glyph[i].unit != text[i]) return false;
    return true;
}

// Capture actual live slots. The already-completed outer native measurement
// created missing entries or ran any failure/reset side effects. Reject the
// entire line on a sentinel, missing record, special advance or control unit.
static int resolve(Sequence* dst, const Sequence* cached, const Byte* font, const Unit* text, Word n) {
    Word begin = field<Word>(font, 0x84), end = field<Word>(font, 0x88);
    if (!begin || end < begin || ((end - begin) & 3)) return -1;
    Word count = (end - begin) / 4;
    int width = 0;
    for (Word i = 0; i < n; ++i) {
        Unit unit = text[i];
        if (unit < 0x20 || (unit >= 0xD800 && unit <= 0xDFFF)) return -1;
        Unit live = field<Unit>(font, 0x94 + 2 * unit);
        Unit slot = cached ? cached->glyph[i].slot : live;
        if (slot != live) return -1;
        Byte advance = field<Byte>(font, 0x20094 + unit);
        if (slot == 0xFFFF || slot >= count || !advance || advance == 0xFF) return -1;
        if (dst) {
            dst->glyph[i].unit = unit;
            dst->glyph[i].slot = slot;
        }
        width += advance;
    }
    return text[n] == 0 ? width : -1;
}

// The sentinel's next and prev are MRU and LRU. Bucket lookup only
// examines candidates with matching hash and exact key. No timestamp wrap.
static void promote(Pool& pool, Word id) {
    Entry& anchor = pool.entries[0];
    if (anchor.next == id) return;
    Entry& e = pool.entries[id];
    pool.entries[e.prev].next = e.next;
    pool.entries[e.next].prev = e.prev;
    e.prev = 0;
    e.next = anchor.next;
    pool.entries[e.next].prev = id;
    anchor.next = id;
}

static Word insert(Pool& pool, Word hash) {
    Word id;
    if (pool.used == Capacity) {
        id = pool.entries[0].prev;
        Entry& old = pool.entries[id];
        Word* chain = &pool.bucket[old.hash % Buckets];
        while (*chain != id) chain = &pool.entries[*chain].chain;
        *chain = old.chain;
        promote(pool, id);
    } else {
        id = ++pool.used;
        Entry& e = pool.entries[id];
        e.next = pool.entries[0].next;
        pool.entries[e.next].prev = id;
        pool.entries[0].next = id;
    }
    Word& bucket = pool.bucket[hash % Buckets];
    pool.entries[id].chain = bucket;
    bucket = id;
    return id;
}

static int measure(const Byte* canvasFrame, const Byte* font, const Unit* text,
                   Word tint, Word outline, Word expected, Sequence* snapshot) {
    if (!stableDraw(canvasFrame, font, tint, outline)) return -1;
    Word fontId = reinterpret_cast<Word>(font);
    Word hash = ((fontId >> 4) ^ tint ^ (outline << 16)) * 16777619u;
    Word n = 0;
    while (n <= MaxUnits && text[n]) {
        hash = (hash ^ text[n]) * 16777619u;
        ++n;
    }
    if (!n || n > MaxUnits || (snapshot && n != expected) || !tryLock()) return -1;
    Pool* pool = poolUnderLock();
    if (!pool) { unlock(); return -1; }
    hash ^= hash >> 16;
    Word id = pool->bucket[hash % Buckets];
    while (id) {
        const Entry& e = pool->entries[id];
        if (e.hash == hash && e.fontId == fontId && e.tint == tint &&
            e.outline == outline && sameText(e.seq, text, n)) break;
        id = e.chain;
    }
    int width = -1;
    if (id) width = resolve(snapshot, &pool->entries[id].seq, font, text, n);
    if (width >= 0) {
        promote(*pool, id);
        if (snapshot) snapshot->length = n;
    } else if (snapshot && resolve(snapshot, 0, font, text, n) >= 0) {
        // Only learn on the inner pass, after native outer width had the
        // opportunity to generate missing glyphs. First observation stays cold.
        if (!id) id = insert(*pool, hash);
        else promote(*pool, id);
        Entry& e = pool->entries[id];
        e.hash = hash;
        e.fontId = fontId;
        e.tint = tint;
        e.outline = outline;
        e.seq.length = n;
        for (Word i = 0; i < n; ++i) e.seq.glyph[i] = snapshot->glyph[i];
    }
    unlock();
    return width;
}
} // namespace p1_names_detail

static __declspec(noinline) int __cdecl p1NamesPrepare(unsigned char* frame, const unsigned char* font) {
    namespace names = p1_names_detail;
    if (names::field<names::Word>(frame, 0x1C)) return -1;
    return names::measure(names::field<const unsigned char*>(frame, 0), font,
        names::field<const names::Unit*>(frame, 0x20), names::field<names::Word>(frame, -0x24),
        names::field<names::Byte>(frame, 0x18), names::field<names::Word>(frame, -0x30),
        reinterpret_cast<names::Sequence*>(frame - 0x134));
}

static __declspec(noinline) int __cdecl p1NamesOuterWidth(const unsigned char* frame,
                                                          const unsigned char* font) {
    namespace names = p1_names_detail;
    const unsigned char* style = names::field<const unsigned char*>(
        names::field<const unsigned char*>(frame, -0x78), 0x58);
    if (style != reinterpret_cast<const unsigned char*>(0x056CBFAC)) return -1;
    return names::measure(frame, font, names::field<const names::Unit*>(frame, 0x14),
        names::field<names::Word>(frame, 0x10), names::field<names::Byte>(style, 1), 0, 0);
}

extern "C" __declspec(naked) void __cdecl p1_names_outer() {
    __asm {
        // At 038BE5EF, EAX=text, EDX=previously loaded virtual width target,
        // EDI=font and -1 is already on the stack. Preserve dynamic dispatch.
        push edx
        push eax
        push edi
        push ebp
        call p1NamesOuterWidth
        add esp, 8
        test eax, eax
        js nativeWidth
        add esp, 12
        jmp done
    nativeWidth:
        pop eax
        pop edx
        push eax
        mov ecx, edi
        call edx
    done:
        push 038BE5F4h
        ret
    }
}

extern "C" __declspec(naked) void __cdecl p1_names_frame() {
    // Non-SEH 038F74D0 uses EBP-relative locals, pops its saved registers,
    // checks its original cookie and restores ESP from EBP on every exit.
    __asm {
        sub esp, 100h
        mov dword ptr [ebp-134h], 0
        mov eax, dword ptr ds:[055B3BDCh]
        push 038F74DBh
        ret
    }
}

extern "C" __declspec(naked) void __cdecl p1_names_measure() {
    __asm {
        // Native "-1" is already pushed. Only the simple canvas dispatch
        // tail-calls this font draw with return PC 038BE623.
        cmp dword ptr [ebp+4], 038BE623h
        jne original
        push esi
        push ebp
        call p1NamesPrepare
        add esp, 8
        test eax, eax
        js reload
        add esp, 4
        jmp resume
    reload:
        mov eax, [esi]
        mov edx, [eax+24h]
    original:
        push ebx
        mov ecx, esi
        call edx
    resume:
        push 038F756Ch
        ret
    }
}

extern "C" __declspec(naked) void __cdecl p1_names_glyph() {
    __asm {
        mov edx, [ebp-24h]
        cmp edx, [ebp-134h]
        jae nativeLookup
        mov eax, [ebp+edx*4-130h]
        movzx edx, word ptr [esp+4]
        cmp ax, dx
        jne nativeLookup
        shr eax, 16
        cmp ax, [ecx+edx*2+94h]
        jne nativeLookup
        cmp byte ptr [ecx+edx+20094h], 0
        je nativeLookup
        mov edx, [ecx+84h]
        mov ecx, [ecx+88h]
        sub ecx, edx
        sar ecx, 2
        cmp eax, ecx
        jae nativeLookup
        lea eax, [edx+eax*4]
        ret 4
    nativeLookup:
        mov ecx, esi
        push 038F6600h
        ret
    }
}
