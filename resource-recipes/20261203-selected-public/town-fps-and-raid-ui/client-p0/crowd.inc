// P0-B. DNF.imefix.exe SHA-256 c8e15394b38a18319911e3da3e451b697fd35a8a71a396c2f158092ddfb32e65.
// Freestanding MSVC/i386. Every native address below is a VA in that image.
//
// 02886C39 -> 02885980. First loop: 028859AA skips empty, 028859B9 body,
// 02885A45/5F/6A preserve the 0x211/object gates, 02885A87 calls [vptr+20h],
// 02885AAC loops unsigned-below, 02885AB2 leaves. At 026BD217 the client
// installs vptr 049DB734. Slot 049DB754 contains 026A2120, whose 026A238F
// calls 0269FC90, including its null-[actor+D8h] path via 026A238D.
// All executable sections have one E8/E9 rel32 reference to 0269FC90, and
// the image contains no absolute pointer to that entry. The later optional
// +28h loop (02885B2D) and final +24h loop (02885C17) dispatch 0269DD60
// and 0269DD50 for this vtable. Both consume [actor+1084h]. Normal outer
// exit is 02885C4E/ret 8, bounds failures call 03E738B1 at 02885C56.
//
// 0269FC99 sets visibility; 0269FCA7/FCB8 implement the initial override.
// FCC8/FCDE require context and option 0Dh. FCEB/FCFD implement the joint
// state/option 0Eh hide at FCFF. FD1A/FD2F exit on either byte == 1,
// FD3B exits for self. FD5D/FD66, FDD5/FDDE and FE3E/FE47 dispatch the
// native decoders: zero target value goes to FE91, equal nonzero identity
// at FE8B skips crowd handling. FE98 exits for null manager. FEC6..FEF9
// retain the x87/SSE ordered-equality tests: exact 1 -> 20, +/-0 -> 5,
// otherwise 10 (including unordered). FF8A is the last RET; FF8B is
// padding, FF8C and FF90 are the first two FD66 jump-table entries.
//
// Changes start after those gates. FF09: signed count <= limit keeps the
// current flag. FF49 skips a null checked cast. FF5E skips distance >=
// target distance; FF64 hides only for strictly MORE than limit closer.
// FF7D is the sole late clear. Even a successful "keep" must never set 1.

extern "C" {

typedef unsigned int CrowdWord;
typedef int (__thiscall *CrowdUnary)(void *, int);
typedef void *(__thiscall *CrowdObjectAt)(void *, int);
typedef void *(__cdecl *CrowdCast)(void *);
typedef int (__thiscall *CrowdDistance)(void *, void *, int);

static inline CrowdWord crowdBits(const void *p, unsigned offset) {
    return *reinterpret_cast<const volatile CrowdWord *>(
        reinterpret_cast<CrowdWord>(p) + offset);
}

static inline void *crowdPointer(const void *p, unsigned offset) {
    return reinterpret_cast<void *>(crowdBits(p, offset));
}

static inline CrowdWord crowdGeneration() {
    return *reinterpret_cast<volatile CrowdWord *>(0x072FCF30);
}

static inline void *crowdSelf() {
    return *reinterpret_cast<void *volatile *>(0x057B6FB8);
}

static inline CrowdDistance crowdMetric(void *object) {
    return reinterpret_cast<CrowdDistance>(crowdBits(crowdPointer(object, 0), 0x0C));
}

struct CrowdList {
    void *manager;
    CrowdWord begin, end;
    void *self;
    CrowdWord mode;
    int limit;
};

struct CrowdView {
    void *position;
    int x, y;
    CrowdWord scale;
};

struct CrowdPass {
    CrowdWord generation;  // [outer EBP-98h]
    int valid;             // [outer EBP-94h]
    CrowdList list;
    CrowdView view;
    int typeCount;
    int used;
    int nearest[21];       // 20 is the largest native limit
};

static_assert(sizeof(void *) == 4 && sizeof(CrowdPass) <= 0x98 - 8,
              "CrowdPass overlaps the native locals");

// Keep all object pointers and distances on the enclosing native stack.
// The single aligned root word is a generation, never a stack pointer.
// A nested/concurrent outer invocation expires the older snapshot. Unwind
// needs no cleanup. Return-address provenance below excludes other virtual
// slots, the later loops and independent calls even at the same stack depth.
__declspec(naked) void __cdecl crowdPassEnter() {
    __asm {
        sub esp, 098h
        mov eax, 1
        lock xadd dword ptr ds:[072FCF30h], eax
        inc eax
        mov [ebp-098h], eax
        mov dword ptr [ebp-094h], 0
        push esi
        push edi
        push 02885988h
        ret
    }
}

// The low-population cache reads only the manager vector and the self
// pointer value. A missing or unreadable pointee is legal before FF09.
static inline bool crowdSameShape(const CrowdList &list, void *actor) {
    return crowdPointer(actor, 0xC8) == list.manager &&
           crowdBits(list.manager, 0x0C) == list.begin &&
           crowdBits(list.manager, 0x10) == list.end && crowdSelf() == list.self;
}

static inline bool crowdSameList(const CrowdList &a, const CrowdList &b) {
    return a.manager == b.manager && a.begin == b.begin && a.end == b.end &&
           a.self == b.self && a.mode == b.mode && a.limit == b.limit;
}

static inline bool crowdTakeView(void *self, CrowdView &view) {
    // Reached only after a count above the limit. Only this self metric has
    // the verified coordinate/scale dependencies. 026795D0 reads Y(1), X(0)
    // through 0288FA70 on each operand. With flag zero, 02679626 loads the
    // scale at 057C2918. CVTTSS2SI precedes the integer square; SQRTSD and
    // CVTTSD2SI quantize the result, with 0x7D2B7500 on a negative result.
    if (!self || crowdMetric(self) != reinterpret_cast<CrowdDistance>(0x026795D0))
        return false;
    view.position = crowdPointer(self, 0xB8);
    if (!view.position)
        return false;
    const CrowdUnary coord = reinterpret_cast<CrowdUnary>(0x0288FA70);
    view.y = coord(view.position, 1);
    view.x = coord(view.position, 0);
    view.scale = crowdBits(reinterpret_cast<void *>(0x057C2918), 0);
    return true;
}

static inline bool crowdSameView(const CrowdView &a, const CrowdView &b) {
    return a.position == b.position && a.x == b.x && a.y == b.y && a.scale == b.scale;
}

// Keep the smallest (limit+1) distances from the complete collection.
// Equal values occupy distinct slots, including multiple list entries for
// one object. nearest[limit] < target is exactly native FF64 when full.
static inline void crowdInsert(CrowdPass &pass, int distance) {
    int i = pass.used;
    if (i > pass.list.limit) {
        i = pass.list.limit;
        if (distance >= pass.nearest[i])
            return;
    } else {
        ++pass.used;
    }
    while (i && pass.nearest[i-1] > distance) {
        pass.nearest[i] = pass.nearest[i-1];
        --i;
    }
    pass.nearest[i] = distance;
}

static inline int crowdDiscard(CrowdPass &pass) {
    pass.valid = 0;
    return -1;
}

__declspec(noinline) int __cdecl crowdDecision(CrowdPass *context, void *actor,
                                               CrowdWord mode, int limit) {
    CrowdPass &pass = *context;
    const CrowdWord generation = crowdGeneration();
    if (pass.generation != generation) {
        pass.valid = 0;
        pass.generation = generation;
    }
    if (limit != 5 && limit != 10 && limit != 20)
        return crowdDiscard(pass);
    CrowdList list;
    list.manager = crowdPointer(actor, 0xC8);
    if (!list.manager)
        return crowdDiscard(pass);  // FE98 already exits before the hook
    list.begin = crowdBits(list.manager, 0x0C);
    list.end = crowdBits(list.manager, 0x10);
    if (list.end < list.begin || ((list.end - list.begin) & 3) ||
        list.end - list.begin > 0x7FFFFFFFu)
        return crowdDiscard(pass);
    list.self = crowdSelf();
    list.mode = mode;
    list.limit = limit;
    const bool sameList = pass.valid && crowdSameList(pass.list, list);
    if (sameList && pass.typeCount <= limit)
        return 0;

    CrowdView view;
    const bool ranked = sameList && crowdTakeView(list.self, view) &&
                        crowdSameView(view, pass.view);
    if (!ranked) {
        pass.valid = 0;
        // 0287A190 snapshots vector length and calls each object's +3Ch(12h).
        // The independent 01E36310 registry/type check below can reject
        // entries which were included in this count.
        pass.typeCount = reinterpret_cast<CrowdUnary>(0x0287A190)(list.manager, 0x12);
        if (!crowdSameShape(list, actor) || pass.generation != crowdGeneration())
            return crowdDiscard(pass);
        pass.list = list;
        if (pass.typeCount <= limit) {
            pass.valid = 1;
            return 0;  // no self vtable, position or candidate distance reads
        }
        if (!crowdTakeView(list.self, view) || !crowdSameShape(list, actor))
            return crowdDiscard(pass);
    }

    // FF1C calls TARGET -> self. FF59 calls SELF -> candidate. Only the
    // latter is shared. A target can override its metric independently.
    const int target = crowdMetric(actor)(actor, list.self, 0);
    if (!crowdSameShape(list, actor))
        return crowdDiscard(pass);
    if (!ranked) {
        pass.used = 0;
        const int count = static_cast<int>((list.end - list.begin) / 4);
        for (int i = 0; i < count; ++i) {
            void *entry = reinterpret_cast<CrowdObjectAt>(0x0287A870)(list.manager, i);
            void *candidate = reinterpret_cast<CrowdCast>(0x01E36310)(entry);
            if (!crowdSameShape(list, actor))
                return crowdDiscard(pass);
            if (candidate) {
                crowdInsert(pass, crowdMetric(list.self)(list.self, candidate, 0));
                if (!crowdSameShape(list, actor))
                    return crowdDiscard(pass);
            }
        }
    }
    CrowdView after;
    if (pass.generation != crowdGeneration() || !crowdTakeView(list.self, after) ||
        !crowdSameView(view, after) || !crowdSameShape(list, actor))
        return crowdDiscard(pass);
    pass.view = view;
    pass.valid = 1;
    return pass.used > limit && pass.nearest[limit] < target ? 1 : 0;
}

__declspec(naked) void __cdecl crowdAfterGates() {
    __asm {
        cmp dword ptr [ebp+4], 026A2394h
        jne native_scan
        mov eax, [ebp]
        cmp dword ptr [eax+4], 02885A89h
        jne native_scan
        mov eax, [eax]
        sub eax, 098h
        push dword ptr [ebp-8]
        push dword ptr [ebp-4]
        push esi
        push eax
        call crowdDecision
        add esp, 16
        test eax, eax
        js retry_native
        jz keep
        push ebx                 // match the native push at FF15
        push 0269FF7Dh           // native clear then pop EBX/EDI/ESI
        ret
    keep:
        push 0269FF85h           // keep initial/overridden visibility
        ret
    retry_native:
        cmp dword ptr [esi+0C8h], 0  // a native callback may detach the actor
        je keep                      // same exit as FE98
    native_scan:
        mov ecx, [esi+0C8h]      // displaced FEF9
        push 0269FEFFh           // push 12h, then the entire native tail
        ret
    }
}

} // extern "C"
