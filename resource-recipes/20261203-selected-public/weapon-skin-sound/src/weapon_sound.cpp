using u8 = unsigned char;
using u32 = unsigned int;

namespace {

constexpr u32 kOriginalGetWeaponSound = 0x0255E600;
constexpr u32 kItemVTable = 0x049D0B14;
constexpr u32 kSceneData = 0x072E4140;
constexpr u32 kWeaponSlot = 12;
constexpr u32 kRoleWornBase = 0x3230;
constexpr u32 kRoleKey = 0x6864;
constexpr u32 kItemLayerOverride = 0x1038;
constexpr u32 kAvatarLayerOffset = 0xFDC;
constexpr u32 kVirtualQuerySlot = 0x06F21038;
constexpr u32 kBindingBuckets = 32;

struct MemoryBasicInformation32 {
    u32 baseAddress;
    u32 allocationBase;
    u32 allocationProtect;
    u32 regionSize;
    u32 state;
    u32 protect;
    u32 type;
};

static_assert(sizeof(MemoryBasicInformation32) == 28, "VirtualQuery x86 ABI");

struct Binding {
    u8* role;
    u8* scene;
    u8* sample;
    u8* weapon;
    u32 key;
    u8 active;
    u8 padding[3];
    Binding* next;
};

static_assert(sizeof(Binding) == 0x1C, "weapon-skin binding ABI");

using VirtualQuery32 = u32(__stdcall*)(const void*, MemoryBasicInformation32*, u32);
using GetWeaponSound32 = bool(__thiscall*)(void*);

bool Readable(const void* address, u32 size) {
    u32 cursor = reinterpret_cast<u32>(address);
    if (!cursor || size > ~cursor) return false;

    const u32 end = cursor + size;
    const auto query = *reinterpret_cast<VirtualQuery32*>(kVirtualQuerySlot);

    for (;;) {
        MemoryBasicInformation32 info;
        if (!query(reinterpret_cast<const void*>(cursor), &info, sizeof(info))) return false;
        if (info.state != 0x1000 || (info.protect & 0x101) != 0) return false;

        const u32 next = info.baseAddress + info.regionSize;
        if (!next || next <= cursor) return false;
        if (next >= end) return true;
        cursor = next;
    }
}

Binding* FindBinding(u8* role) {
    if (!Readable(role, kRoleKey + sizeof(u32))) return nullptr;

    const u32 roleAddress = reinterpret_cast<u32>(role);
    const u32 bucket = ((roleAddress ^ (roleAddress >> 8)) >> 4) & (kBindingBuckets - 1);
    auto** link = reinterpret_cast<Binding**>(kSceneData + 12 + bucket * sizeof(Binding*));
    if (!Readable(link, sizeof(Binding*))) return nullptr;

    Binding* binding = *link;
    const u32 roleKey = *reinterpret_cast<u32*>(role + kRoleKey);
    while (binding) {
        if (!Readable(binding, sizeof(Binding))) return nullptr;
        if (binding->role == role && binding->key == roleKey) return binding;
        binding = binding->next;
    }
    return nullptr;
}

bool HasValidWeaponSkinBinding(void* weapon, void* role) {
    if (!Readable(weapon, kItemLayerOverride + sizeof(void*))) return false;
    if (!Readable(role, kRoleKey + sizeof(u32))) return false;

    auto* weaponBytes = static_cast<u8*>(weapon);
    auto* roleBytes = static_cast<u8*>(role);
    if (*reinterpret_cast<u32*>(weaponBytes) != kItemVTable) return false;

    const u32 wornOffset = kRoleWornBase + kWeaponSlot * sizeof(void*);
    auto* wornWeapon = *reinterpret_cast<u8**>(roleBytes + wornOffset);
    if (wornWeapon != weapon) return false;

    Binding* binding = FindBinding(roleBytes);
    if (!binding || !binding->active) return false;

    u8* sample = binding->sample;
    if (!Readable(sample, 0xFF4)) return false;
    if (*reinterpret_cast<u32*>(sample) != kItemVTable) return false;

    auto* expectedLayer = sample + kAvatarLayerOffset;
    auto* actualLayer = *reinterpret_cast<u8**>(weaponBytes + kItemLayerOverride);
    return actualLayer == expectedLayer;
}

bool __cdecl EvaluateWeaponSound(void* weapon, void* role) {
    const auto original = reinterpret_cast<GetWeaponSound32>(kOriginalGetWeaponSound);
    if (original(weapon)) return true;
    return HasValidWeaponSkinBinding(weapon, role);
}

}  // namespace

extern "C" __declspec(naked) void WeaponSoundHook() {
    __asm {
        pushfd
        pushad

        mov eax, dword ptr [esp + 16]
        mov ecx, dword ptr [esp + 24]
        push eax
        push ecx
        call EvaluateWeaponSound
        add esp, 8
        movzx eax, al

        mov dword ptr [esp + 28], eax
        popad
        popfd
        ret
    }
}
