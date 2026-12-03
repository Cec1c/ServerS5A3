// DNF 90, x86. All addresses refer to the pinned fixed-base image.
// Only the two queued paths use ShadowLock. Native writes retain their COM calls.
#include <intrin.h>
#pragma intrinsic(__movsb)
namespace sprites {
using U32 = unsigned long;
using Byte = unsigned char;
using Com = void*;
constexpr U32 slots = 8000, stride = 112;
template<class T> inline T& mem(U32 address) { return *reinterpret_cast<T*>(address); }
template<class F> inline F method(Com object, unsigned i) {
    return reinterpret_cast<F>((*reinterpret_cast<void***>(object))[i]);
}
using GetHeap = void* (__stdcall*)();
using Allocate = void* (__stdcall*)(void*, U32, U32);
using Free = int (__stdcall*)(void*, U32, void*);
using Lock = long (__stdcall*)(Com, U32, U32, void**, U32);
using Unlock = long (__stdcall*)(Com);
using Release = U32 (__stdcall*)(Com);
struct State {
    Byte* shadow;
    Com vb;
    U32 first, end;        // Completed CPU writes. end==0 denotes empty.
    U32 highWater;         // Exclusive GPU end in this VB generation.
    bool discard, rescan;
};
static_assert(sizeof(State) <= 0x38, "P1-A root overlaps P1-B");
inline State& state() { return mem<State>(0x072fcf60); }
inline U32& cursor() { return mem<U32>(0x06590bb4); }
inline U32& count() { return mem<U32>(0x065d14ec); }
struct Bucket { Com texture; U32 n; };
inline Bucket& bucket(U32 i) { return mem<Bucket>(0x065d14b0 + 8*i); }
inline Com& ordinary(U32 i) { return mem<Com>(0x06590be0 + 32*i); }

void dropBatch() {
    // Each bucket owns one reference per occurrence, including duplicate textures.
    // The ED1C retry holds its own reference outside both collections.
    for (U32 i = 0; i < 6; ++i) {
        Bucket& b = bucket(i);
        Com t = b.texture;
        U32 n = b.n;
        b.texture = nullptr;
        b.n = 0;
        if (t) while (n--) method<Release>(t, 2)(t);
    }
    U32 n = count();
    count() = 0;
    for (U32 i = 0; i < n && i < slots; ++i) {
        Com t = ordinary(i);
        ordinary(i) = nullptr;
        if (t) method<Release>(t, 2)(t);
    }
    mem<U32>(0x06590bb8) = cursor();
}
void resetState() {
    State& s = state();
    // Reset/creation/discard are final for the old queue, even on same-address reuse.
    dropBatch();
    mem<void*>(0x065d14e8) = nullptr;
    s.end = s.first = s.highWater = 0;
    s.vb = nullptr;
    s.discard = true;
    s.rescan = false;
}
void releaseState() {
    resetState();
    State& s = state();
    if (s.shadow) {
        mem<Free>(0x06e85974)(mem<GetHeap>(0x06e85b34)(), 0, s.shadow);
        s.shadow = nullptr;
    }
}
extern "C" long __stdcall ShadowLock(Com vb, U32 offset, U32 bytes, void** output, U32 flags) {
    State& s = state();
    *output = nullptr;
    if (!vb || cursor() >= slots || bytes != stride || offset != cursor()*stride)
        return static_cast<long>(0x8876086cUL);
    if (s.vb != vb) {
        if (s.vb) resetState();
        s.vb = vb;
        s.discard = true;
    }
    if (!s.shadow) {
        s.shadow = static_cast<Byte*>(mem<Allocate>(0x06e85968)(
            mem<GetHeap>(0x06e85b34)(), 0, slots*stride));
        if (!s.shadow) return static_cast<long>(0x8007000eUL);
    }
    if (flags == 0x2000) s.discard = true;
    *output = s.shadow + offset;
    return 0;
}
void completeWrite() {
    State& s = state();
    U32 slot = cursor();
    if (!s.end || slot < s.first) s.first = slot;
    if (s.end < slot + 1) s.end = slot + 1;
    mem<void*>(0x065d14e8) = nullptr;
}
extern "C" void __cdecl EndBucket() { completeWrite(); }
extern "C" void __cdecl EndOrdinary() {
    if (count() < slots) completeWrite();
    else mem<void*>(0x065d14e8) = nullptr; // .a4rx will reject this uncommitted write
}
void nativeDiscard() {
    State& s = state();
    // Already issued draws keep their order. If a direct caller interleaves a
    // write with queued sprites, recover only the still-live slots at next Flush.
    s.rescan = count() != 0 || bucket(0).texture != nullptr;
    s.discard = true;
    s.first = s.end = s.highWater = 0;
}
void nativeAppend() {
    // A native NOOVERWRITE may be issued directly while earlier quads are
    // queued. Their later upload may intersect the GPU high-water mark, in
    // which case upload() renames the VB and restores every queued slot.
    State& s = state();
    if (cursor() + 1 > s.highWater) s.highWater = cursor() + 1;
    s.rescan = count() != 0 || bucket(0).texture != nullptr;
    s.first = s.end = 0;
}
void includeSlot(U32 slot, U32& first, U32& end) {
    if (slot < first) first = slot;
    if (slot >= end) end = slot + 1;
}
bool upload(Com device) {
    State& s = state();
    U32 first = s.end ? s.first : slots;
    U32 end = s.end < cursor() ? s.end : cursor();
    bool tail = s.end > cursor() && cursor() < slots;
    if (s.rescan) {
        // Rare shared VB interleaving. Covers every queued index, even on DISCARD.
        for (U32 i = 0; i < 6; ++i)
            for (U32 j = 0; j < bucket(i).n; ++j)
                includeSlot(mem<unsigned short>(0x065cf3e0 + 2*(700*i+j)), first, end);
        for (U32 i = 0; i < count(); ++i)
            includeSlot(mem<U32>(0x06590be4 + 32*i), first, end);
    }
    s.end = tail ? cursor()+1 : 0;
    s.first = tail ? cursor() : 0;
    s.rescan = false;
    if (device && first >= end) return true;
    Com vb = mem<Com>(0x06590bac);
    void* dst = nullptr;
    if (device && s.shadow && s.vb == vb && vb && end <= slots) {
        const U32 flags = (s.discard || first < s.highWater) ? 0x2000 : 0x1000;
        U32 size = (end-first)*stride;
        long hr = method<Lock>(vb,11)(vb, first*stride, size, &dst, flags);
        if (hr >= 0) {
            if (dst) __movsb(static_cast<Byte*>(dst), s.shadow + first*stride, size);
            hr = method<Unlock>(vb,12)(vb);
            if (dst && hr >= 0) {
                s.highWater = end;
                s.discard = false;
                return true;
            }
        }
    }
    dropBatch();
    s.highWater = 0;
    s.discard = true;
    return false;
}
} // namespace sprites
using sprites::upload;
using sprites::nativeDiscard;
using sprites::nativeAppend;
using sprites::releaseState;
using sprites::resetState;
extern "C" __declspec(naked) void FlushGate() {
    __asm {
        mov edi,eax
        push eax
        call upload
        add esp,4
        test al,al
        jz done
        push 0387D06Eh
        ret
    done:
        push 0387D8F3h
        ret
    }
}
// Lost-device branch retains the original manager notification after dropping the batch.
extern "C" __declspec(naked) void LostFlush() {
    __asm {
        pushad
        push 0
        call upload
        add esp,4
        popad
        push 03815EA0h
        ret
    }
}
#define PRESERVE_CALL(fn) __asm pushad __asm call fn __asm popad
#define RESUME(addr) __asm push addr __asm ret
#define SHARED(name, onWrite, flags, next) extern "C" __declspec(naked) void name() { \
    PRESERVE_CALL(onWrite) __asm push flags RESUME(next) }
SHARED(ImmediateAppend, nativeAppend, 01000h, 0387DAB7h)
SHARED(ImmediateDiscard, nativeDiscard,02000h, 0387DAD6h)
SHARED(LineDiscard, nativeDiscard,     02000h, 0387DF55h)
SHARED(PointsDiscard, nativeDiscard,   02000h, 0387E20Eh)
SHARED(SpecialDiscard, nativeDiscard,  02000h, 0387F285h)

#define FRAME_RESET(name, stackBytes, next) extern "C" __declspec(naked) void name() { \
    PRESERVE_CALL(resetState) __asm push ebp __asm mov ebp,esp __asm sub esp,stackBytes RESUME(next) }
FRAME_RESET(DiscardQueues,034h,0387D946h)
FRAME_RESET(RecreateVB,8,0387CEB6h)
FRAME_RESET(CreateVB,8,0387E456h)
extern "C" __declspec(naked) void ReleaseVB() {
    PRESERVE_CALL(releaseState)
    __asm push ebx
    __asm xor ebx,ebx
    __asm push esi
    __asm mov esi,ecx
    RESUME(0387E706h)
}

#include "p1_names.inc"
#include "p1_format.inc"
