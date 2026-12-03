#include <windows.h>

#include <cstdint>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <vector>

namespace {

constexpr std::uint32_t kHookVa = 0x072E5370;
constexpr std::uint32_t kSectionVa = 0x072E5000;
constexpr std::uint32_t kSectionSize = 0x1000;
constexpr std::uint32_t kOriginalVa = 0x0255E600;
constexpr std::uint32_t kOriginalCounter = 0x0255EFF0;
constexpr std::uint32_t kVirtualQuerySlot = 0x06F21038;
constexpr std::uint32_t kDataVa = 0x072E4000;
constexpr std::uint32_t kDataSize = 0x1000;
constexpr std::uint32_t kMapBase = 0x072E0000;
constexpr std::uint32_t kMapSize = 0x30000;
constexpr std::uint32_t kObjectsVa = 0x072E6000;
constexpr std::uint32_t kObjectsSize = 0x10000;
constexpr std::uint32_t kBindingVa = 0x072E6000;
constexpr std::uint32_t kSampleVa = 0x072E7000;
constexpr std::uint32_t kWeaponVa = 0x072E8000;
constexpr std::uint32_t kRoleVa = 0x072EA000;
constexpr std::uint32_t kItemVTable = 0x049D0B14;

struct Capture {
    std::uint32_t ebx;
    std::uint32_t esi;
    std::uint32_t edi;
    std::uint32_t ebp;
    std::uint32_t espBeforeHook;
    std::uint32_t result;
    std::uint32_t flags;
    std::uint32_t stackPreserved;
};

struct Binding {
    std::uint8_t* role;
    std::uint8_t* scene;
    std::uint8_t* sample;
    std::uint8_t* weapon;
    std::uint32_t key;
    std::uint8_t active;
    std::uint8_t padding[3];
    Binding* next;
};

static_assert(sizeof(Binding) == 0x1C);

extern "C" int __cdecl CallHook(void* weapon, void* role, Capture* capture);

extern "C" __declspec(naked) int __cdecl CallHook(void* weapon, void* role, Capture* capture) {
    __asm {
        stc
        pushfd
        pushad

        mov ecx, dword ptr [esp + 40]
        mov ebx, dword ptr [esp + 44]
        mov edx, dword ptr [esp + 48]
        mov dword ptr [edx + 16], esp
        mov esi, 11111111h
        mov edi, 22222222h
        mov ebp, 33333333h
        mov eax, 072E5370h
        call eax

        mov dword ptr [edx + 20], eax
        mov dword ptr [edx + 0], ebx
        mov dword ptr [edx + 4], esi
        mov dword ptr [edx + 8], edi
        mov dword ptr [edx + 12], ebp
        cmp esp, dword ptr [edx + 16]
        sete byte ptr [edx + 28]

        popad
        popfd
        pushfd
        pop ecx
        mov edx, dword ptr [esp + 12]
        mov dword ptr [edx + 24], ecx
        mov eax, dword ptr [edx + 20]
        ret
    }
}

void* MapFixed(std::uint32_t address, std::uint32_t size, DWORD protection) {
    void* result = VirtualAlloc(
        reinterpret_cast<void*>(address), size, MEM_RESERVE | MEM_COMMIT, protection);
    if (!result) {
        std::printf("VirtualAlloc 0x%08X failed: %lu\n", address, GetLastError());
        std::exit(2);
    }
    return result;
}

std::vector<std::uint8_t> ReadFile(const char* path) {
    std::ifstream stream(path, std::ios::binary);
    if (!stream) {
        std::printf("Cannot open %s\n", path);
        std::exit(2);
    }
    return std::vector<std::uint8_t>(
        std::istreambuf_iterator<char>(stream), std::istreambuf_iterator<char>());
}

std::uint8_t* Role() { return reinterpret_cast<std::uint8_t*>(kRoleVa); }
std::uint8_t* Weapon() { return reinterpret_cast<std::uint8_t*>(kWeaponVa); }
std::uint8_t* Sample() { return reinterpret_cast<std::uint8_t*>(kSampleVa); }
Binding* BindingSlot() { return reinterpret_cast<Binding*>(kBindingVa); }

std::uint32_t BucketAddress(std::uint32_t roleAddress) {
    const std::uint32_t bucket = ((roleAddress ^ (roleAddress >> 8)) >> 4) & 31;
    return 0x072E414C + bucket * sizeof(std::uint32_t);
}

void ResetObjects() {
    std::memset(reinterpret_cast<void*>(kDataVa), 0, kDataSize);
    std::memset(reinterpret_cast<void*>(kObjectsVa), 0, kObjectsSize);
    *reinterpret_cast<std::uint32_t*>(kOriginalCounter) = 0;

    auto* role = Role();
    auto* weapon = Weapon();
    auto* sample = Sample();
    auto* binding = BindingSlot();

    *reinterpret_cast<std::uint32_t*>(weapon) = kItemVTable;
    *reinterpret_cast<std::uint32_t*>(sample) = kItemVTable;
    *reinterpret_cast<std::uint32_t*>(role + 0x6864) = 0x12345678;
    *reinterpret_cast<std::uint8_t**>(role + 0x3260) = weapon;
    *reinterpret_cast<std::uint8_t**>(weapon + 0x1038) = sample + 0xFDC;

    binding->role = role;
    binding->sample = sample;
    binding->key = 0x12345678;
    binding->active = 1;
    binding->next = nullptr;
    *reinterpret_cast<Binding**>(BucketAddress(kRoleVa)) = binding;
}

bool RunCase(
    const char* name,
    std::uint32_t expected,
    void (*mutate)()) {
    ResetObjects();
    if (mutate) mutate();
    Capture capture{};
    std::printf("calling %s\n", name);
    std::fflush(stdout);
    const int result = CallHook(Weapon(), Role(), &capture);
    const bool registers =
        capture.ebx == kRoleVa && capture.esi == 0x11111111 && capture.edi == 0x22222222 &&
        capture.ebp == 0x33333333;
    const bool stack = capture.stackPreserved != 0;
    const bool flags = (capture.flags & 1) != 0;
    const std::uint32_t calls = *reinterpret_cast<std::uint32_t*>(kOriginalCounter);
    const bool pass = static_cast<std::uint32_t>(result) == expected && calls == 1 &&
        registers && stack && flags;
    std::printf(
        "%-30s result=%u expected=%u original_calls=%u regs=%s stack=%s flags=%s %s\n",
        name,
        static_cast<unsigned>(result),
        expected,
        calls,
        registers ? "ok" : "BAD",
        stack ? "ok" : "BAD",
        flags ? "ok" : "BAD",
        pass ? "PASS" : "FAIL");
    std::printf(
        "  capture ebx=0x%08X esi=0x%08X edi=0x%08X ebp=0x%08X esp=0x%08X flags=0x%08X\n",
        capture.ebx,
        capture.esi,
        capture.edi,
        capture.ebp,
        capture.espBeforeHook,
        capture.flags);
    return pass;
}

}  // namespace

int main() {
    setvbuf(stdout, nullptr, _IONBF, 0);
    MapFixed(kOriginalVa & ~0xFFFu, 0x1000, PAGE_EXECUTE_READWRITE);
    MapFixed(kVirtualQuerySlot & ~0xFFFu, 0x1000, PAGE_READWRITE);
    MapFixed(kMapBase, kMapSize, PAGE_EXECUTE_READWRITE);
    std::printf("mapped fixed regions\n");

    *reinterpret_cast<void**>(kVirtualQuerySlot) = reinterpret_cast<void*>(&VirtualQuery);

    const std::uint8_t originalStub[] = {
        0xFF, 0x05, 0xF0, 0xEF, 0x55, 0x02,  // inc [0255EFF0h]
        0x8A, 0x81, 0xF0, 0x0F, 0x00, 0x00,  // mov al,[ecx+0FF0h]
        0xC3                                // ret
    };
    std::memcpy(reinterpret_cast<void*>(kOriginalVa), originalStub, sizeof(originalStub));

    const auto hookBytes = ReadFile("wasnd.bin");
    std::memcpy(reinterpret_cast<void*>(kSectionVa), hookBytes.data(), hookBytes.size());
    FlushInstructionCache(GetCurrentProcess(), reinterpret_cast<void*>(kSectionVa), kSectionSize);
    FlushInstructionCache(GetCurrentProcess(), reinterpret_cast<void*>(kOriginalVa), sizeof(originalStub));
    std::printf("hook bytes copied: %zu\n", hookBytes.size());

    bool all = true;
    all &= RunCase("native flag accepts", 1, [] {
        Weapon()[0xFF0] = 1;
        *reinterpret_cast<std::uint8_t**>(Role() + 0x3260) = nullptr;
    });
    all &= RunCase("valid binding expand=0", 1, [] { Weapon()[0xFF1] = 0; });
    all &= RunCase("valid binding expand=1", 1, [] { Weapon()[0xFF1] = 1; });
    all &= RunCase("weapon not item", 0, [] {
        *reinterpret_cast<std::uint32_t*>(Weapon()) = 0;
    });
    all &= RunCase("worn slot mismatch", 0, [] {
        *reinterpret_cast<std::uint8_t**>(Role() + 0x3260) = nullptr;
    });
    all &= RunCase("role key mismatch", 0, [] { BindingSlot()->key = 0x87654321; });
    all &= RunCase("binding inactive", 0, [] { BindingSlot()->active = 0; });
    all &= RunCase("layer pointer mismatch", 0, [] {
        *reinterpret_cast<std::uint8_t**>(Weapon() + 0x1038) = nullptr;
    });
    all &= RunCase("sample not item", 0, [] {
        *reinterpret_cast<std::uint32_t*>(Sample()) = 0;
    });
    all &= RunCase("sample pointer invalid", 0, [] { BindingSlot()->sample = nullptr; });
    all &= RunCase("binding pointer invalid", 0, [] {
        *reinterpret_cast<Binding**>(BucketAddress(kRoleVa)) =
            reinterpret_cast<Binding*>(0x00001000);
    });
    all &= RunCase("next pointer invalid", 0, [] {
        auto* decoy = reinterpret_cast<Binding*>(0x072E4900);
        decoy->role = reinterpret_cast<std::uint8_t*>(0x072EA000);
        decoy->key = 0;
        decoy->next = reinterpret_cast<Binding*>(0x00001000);
        *reinterpret_cast<Binding**>(BucketAddress(kRoleVa)) = decoy;
    });

    // Native-first behavior must not depend on a valid role or binding state.
    ResetObjects();
    Weapon()[0xFF0] = 1;
    Capture capture{};
    const int nativeFirst = CallHook(Weapon(), reinterpret_cast<void*>(0x00001000), &capture);
    const bool nativePass = nativeFirst == 1 && *reinterpret_cast<std::uint32_t*>(kOriginalCounter) == 1;
    std::printf("%-30s result=%d expected=1 %s\n", "native-first invalid role", nativeFirst, nativePass ? "PASS" : "FAIL");
    all &= nativePass;

    std::printf("BRANCH_TESTS=%s\n", all ? "PASS" : "FAIL");
    return all ? 0 : 1;
}
