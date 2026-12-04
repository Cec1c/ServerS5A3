// Static x86 freestanding IME compatibility bridge for DNF 90 client
// Ported from S4A21ClientPatch Extensions/ImeFix (MIT-style reference) and adapted
// for 90-client native IMM32 internals, .cftext hook coexistence, and universal CEdit flush.

#include <stdint.h>

typedef void* HWND;
typedef void* HIMC;
typedef uint32_t UINT;
typedef uint32_t WPARAM;
typedef int32_t LPARAM;
typedef int32_t LRESULT;
typedef uint32_t DWORD;
typedef int32_t LONG;
typedef int32_t BOOL;

// Win32 / IMM32 constants
static constexpr UINT kWM_KEYDOWN               = 0x0100;
static constexpr UINT kWM_KEYUP                 = 0x0101;
static constexpr UINT kWM_CHAR                  = 0x0102;
static constexpr UINT kWM_SYSKEYDOWN            = 0x0104;
static constexpr UINT kWM_IME_STARTCOMPOSITION  = 0x010D;
static constexpr UINT kWM_IME_ENDCOMPOSITION    = 0x010E;
static constexpr UINT kWM_IME_COMPOSITION       = 0x010F;
static constexpr UINT kWM_IME_NOTIFY            = 0x0282;
static constexpr UINT kWM_IME_CHAR              = 0x0286;
static constexpr UINT kWM_IME_KEYDOWN           = 0x0290;
static constexpr UINT kWM_IME_KEYUP             = 0x0291;

static constexpr WPARAM kVK_RETURN              = 0x0D;
static constexpr WPARAM kVK_ESCAPE              = 0x1B;

static constexpr LPARAM kGCS_COMPSTR            = 0x0008;
static constexpr LPARAM kGCS_RESULTSTR          = 0x0800;
static constexpr WPARAM kIMN_CLOSECANDIDATE     = 0x0004;
static constexpr DWORD  kNI_CLOSECANDIDATE      = 0x0011;

// 90-client verified addresses
#ifndef IMEFIX_ORIG_WNDPROC
#error IMEFIX_ORIG_WNDPROC must be decoded from the input EXE by the build script
#endif
static constexpr uintptr_t kOrigWndProcChain       = IMEFIX_ORIG_WNDPROC;
static constexpr uintptr_t kImeStateObject         = 0x0568DCB0;
static constexpr uintptr_t kImeMessageDispatch     = 0x03860EE0;
static constexpr uintptr_t kImeHideCandidate       = 0x0385F970;
static constexpr uintptr_t kSetImeCapture          = 0x0385FB10;

static constexpr uintptr_t kImeEnterFlag           = 0x06590638; // +0
static constexpr uintptr_t kImeFlagComposing       = 0x0659063B; // +3
static constexpr uintptr_t kImeFlagEndDirty        = 0x0659063C; // +4
static constexpr uintptr_t kImeFlagHasResult       = 0x0659063D; // +5
static constexpr uintptr_t kImeFlagCapture         = 0x0659063E; // +6
static constexpr uintptr_t kImeFlagCandidate2      = 0x0659063F; // +7
static constexpr uintptr_t kImeCachedHwnd          = 0x06590640;
static constexpr uintptr_t kImeCandidateCount      = 0x0659064C;
static constexpr uintptr_t kImeCursorStart         = 0x0659069C; // [0x06590660 + 0x3C]
static constexpr uintptr_t kImeCursorEnd           = 0x065906A0; // [0x06590660 + 0x40]

static constexpr uintptr_t kImeCompositionBuffer   = 0x0657E430;
static constexpr uintptr_t kImeResultBuffer        = 0x0657EC30;

// .cftext (0x07147A40) custom UI text callback globals
static constexpr uintptr_t kCustomUiFlagPtr        = 0x056711E8;
static constexpr uintptr_t kCustomUiTextCallback   = 0x06590658;

// Native UI focus manager
static constexpr uintptr_t kFocusedControlId       = 0x055ADB00;

// Verified IAT slots in DNF.exe (resolved by Windows loader)
static constexpr uintptr_t kIatImmReleaseContext      = 0x06E84758;
static constexpr uintptr_t kIatImmGetContext          = 0x06E8475C;
static constexpr uintptr_t kIatImmGetCompositionStrW  = 0x06E84760;
static constexpr uintptr_t kIatImmNotifyIME           = 0x06E84778;
static constexpr uintptr_t kIatImmGetDefaultIMEWnd    = 0x06E84788;
static constexpr uintptr_t kIatSendMessageW           = 0x06E8669C;
static constexpr uintptr_t kIatIsWindow               = 0x06E86720;
static constexpr uintptr_t kIatInvalidateRect         = 0x06E8674C;

// RW runtime state block inside .fxstate (zero-initialized in PE image)
static constexpr uintptr_t kStateBlockVa              = 0x072FCE00;

struct ImeFixState {
    uint32_t activeEditor;
    uint32_t activeEditorId;
    uint32_t activeEditorKind; // 1 = CEdit (0x0385B7E0), 2 = CMultiLineEdit (0x0385E8B0)

    uint8_t  compositionActive;
    uint8_t  resultSeen;
    uint8_t  resultCharacterSeen;
    uint8_t  resultBridgeConsumed;
    uint8_t  deferredResultPending;
    uint8_t  inCommittedUiClose;
    uint8_t  inEditorFlush;
    uint8_t  imeReturnForwarded;
    uint8_t  suppressNormalReturnKeyup;
    uint8_t  suppressNormalReturnChar;
    uint8_t  needReturnRepair;
    uint8_t  pad0;

    // Lightweight diagnostic counters
    uint32_t cntStartComp;
    uint32_t cntResultNoChar;
    uint32_t cntResultWithChar;
    uint32_t cntEnterRepaired;
    uint32_t cntCandidateClosed;
    uint32_t cntFlushCalls;
    uint32_t cntCustomPathSkipped;
    uint32_t cntDestroyCleared;
};

static __forceinline ImeFixState* State() {
    return reinterpret_cast<ImeFixState*>(kStateBlockVa);
}

typedef LRESULT(__stdcall* WndProcFn)(HWND, UINT, WPARAM, LPARAM);
typedef int(__thiscall* ImeDispatchFn)(void*, UINT, WPARAM, LPARAM);
typedef int(__thiscall* ImeHideCandidateFn)(void*, int, int);
typedef void(__cdecl* SetImeCaptureFn)(char);

typedef HIMC(__stdcall* ImmGetContextFn)(HWND);
typedef BOOL(__stdcall* ImmReleaseContextFn)(HWND, HIMC);
typedef LONG(__stdcall* ImmGetCompositionStringWFn)(HIMC, DWORD, void*, DWORD);
typedef BOOL(__stdcall* ImmNotifyIMEFn)(HIMC, DWORD, DWORD, DWORD);
typedef HWND(__stdcall* ImmGetDefaultIMEWndFn)(HWND);
typedef LRESULT(__stdcall* SendMessageWFn)(HWND, UINT, WPARAM, LPARAM);
typedef BOOL(__stdcall* IsWindowFn)(HWND);
typedef BOOL(__stdcall* InvalidateRectFn)(HWND, const void*, BOOL);

static __forceinline LRESULT CallOriginalWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    return reinterpret_cast<WndProcFn>(kOrigWndProcChain)(hwnd, msg, wp, lp);
}

static __forceinline HIMC ApiImmGetContext(HWND hwnd) {
    return (*reinterpret_cast<ImmGetContextFn const*>(kIatImmGetContext))(hwnd);
}

static __forceinline BOOL ApiImmReleaseContext(HWND hwnd, HIMC himc) {
    return (*reinterpret_cast<ImmReleaseContextFn const*>(kIatImmReleaseContext))(hwnd, himc);
}

static __forceinline LONG ApiImmGetCompositionStringW(HIMC himc, DWORD idx, void* buf, DWORD len) {
    return (*reinterpret_cast<ImmGetCompositionStringWFn const*>(kIatImmGetCompositionStrW))(himc, idx, buf, len);
}

static __forceinline BOOL ApiImmNotifyIME(HIMC himc, DWORD action, DWORD index, DWORD value) {
    return (*reinterpret_cast<ImmNotifyIMEFn const*>(kIatImmNotifyIME))(himc, action, index, value);
}

static __forceinline HWND ApiImmGetDefaultIMEWnd(HWND hwnd) {
    return (*reinterpret_cast<ImmGetDefaultIMEWndFn const*>(kIatImmGetDefaultIMEWnd))(hwnd);
}

static __forceinline LRESULT ApiSendMessageW(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    return (*reinterpret_cast<SendMessageWFn const*>(kIatSendMessageW))(hwnd, msg, wp, lp);
}

static __forceinline BOOL ApiIsWindow(HWND hwnd) {
    return (*reinterpret_cast<IsWindowFn const*>(kIatIsWindow))(hwnd);
}

static __forceinline BOOL ApiInvalidateRect(HWND hwnd, const void* rect, BOOL erase) {
    return (*reinterpret_cast<InvalidateRectFn const*>(kIatInvalidateRect))(hwnd, rect, erase);
}

// Forward declarations of trampolines to original native methods
extern "C" void __fastcall OrigSingleEditTrampoline(uint32_t editor);
extern "C" void __fastcall OrigMultiEditTrampoline(uint32_t editor);

// Coexistence guard for .cftext hook (0x07147A40):
// When [0x0659063E] == 0 && [0x056711E8] != 0 && [[0x056711E8]+4] != 0 && [0x06590658] != 0,
// .cftext handles IME directly by pushing WM_CHAR to the custom UI callback.
static bool IsCustomCallbackPathActive() {
    if (*reinterpret_cast<volatile uint8_t*>(kImeFlagCapture) != 0) {
        return false;
    }
    uint32_t obj = *reinterpret_cast<volatile uint32_t*>(kCustomUiFlagPtr);
    if (obj == 0) {
        return false;
    }
    if (*reinterpret_cast<volatile uint32_t*>(obj + 4) == 0) {
        return false;
    }
    return *reinterpret_cast<volatile uint32_t*>(kCustomUiTextCallback) != 0;
}

static bool GameBufferHasText(uintptr_t addr) {
    return *reinterpret_cast<volatile uint16_t*>(addr) != 0;
}

static HWND CachedImeHwnd() {
    HWND h = *reinterpret_cast<HWND volatile*>(kImeCachedHwnd);
    if (h != nullptr && ApiIsWindow(h)) {
        return h;
    }
    return nullptr;
}

static LONG CompositionStringBytes(HWND window, DWORD index) {
    if (!window) {
        return -1;
    }
    HWND owner = CachedImeHwnd();
    if (!owner) {
        owner = window;
    }
    HIMC ctx = ApiImmGetContext(owner);
    if (!ctx && owner != window) {
        owner = window;
        ctx = ApiImmGetContext(owner);
    }
    if (!ctx) {
        return -1;
    }
    LONG bytes = ApiImmGetCompositionStringW(ctx, index, nullptr, 0);
    ApiImmReleaseContext(owner, ctx);
    return bytes;
}

static void DispatchNativeIme(UINT msg, WPARAM wp, LPARAM lp) {
    reinterpret_cast<ImeDispatchFn>(kImeMessageDispatch)(
        reinterpret_cast<void*>(kImeStateObject), msg, wp, lp);
}

static void HideNativeImeCandidate() {
    reinterpret_cast<ImeHideCandidateFn>(kImeHideCandidate)(
        reinterpret_cast<void*>(kImeStateObject), -1000, -1000);
}

static void ResetGameImeCapture() {
    volatile uint8_t* cap = reinterpret_cast<volatile uint8_t*>(kImeFlagCapture);
    if (*cap != 0) {
        reinterpret_cast<SetImeCaptureFn>(kSetImeCapture)(0);
    }
}

static bool NativeCandidateStateActive() {
    uint8_t active = *reinterpret_cast<volatile uint8_t*>(kImeFlagComposing);
    uint32_t count = *reinterpret_cast<volatile uint32_t*>(kImeCandidateCount);
    return (active != 0) || (count != 0);
}

static void RetireNativeCandidateState() {
    volatile uint8_t* active = reinterpret_cast<volatile uint8_t*>(kImeFlagComposing);
    if (*active == 0) {
        return;
    }
    *active = 0;
    *reinterpret_cast<volatile uint8_t*>(kImeFlagCandidate2) = 0;
    *reinterpret_cast<volatile uint8_t*>(kImeFlagEndDirty) = 1;
}

static void ClearNativeCandidateList() {
    DispatchNativeIme(kWM_IME_NOTIFY, kIMN_CLOSECANDIDATE, 0);
    volatile uint32_t* count = reinterpret_cast<volatile uint32_t*>(kImeCandidateCount);
    if (*count != 0) {
        *count = 0;
    }
}

static void CloseImeCandidateWindowsFor(HWND root, HWND contextWindow) {
    HIMC ctx = nullptr;
    HWND owner = contextWindow;
    if (owner) {
        ctx = ApiImmGetContext(owner);
    }
    if (!ctx && root && owner != root) {
        owner = root;
        ctx = ApiImmGetContext(owner);
    }
    if (ctx) {
        for (DWORD idx = 0; idx < 4; ++idx) {
            ApiImmNotifyIME(ctx, kNI_CLOSECANDIDATE, idx, 0);
        }
        ApiImmReleaseContext(owner, ctx);
    }
    HWND target = owner ? owner : root;
    if (target) {
        HWND defIme = ApiImmGetDefaultIMEWnd(target);
        if (defIme) {
            for (DWORD idx = 0; idx < 4; ++idx) {
                ApiSendMessageW(defIme, kWM_IME_NOTIFY, kIMN_CLOSECANDIDATE, static_cast<LPARAM>(idx));
            }
        }
    }
}

static void CloseCommittedImeUi(HWND window) {
    ImeFixState* st = State();
    if (!window || st->inCommittedUiClose) {
        return;
    }
    st->inCommittedUiClose = 1;
    HideNativeImeCandidate();
    ClearNativeCandidateList();
    HWND cached = CachedImeHwnd();
    CloseImeCandidateWindowsFor(window, cached ? cached : window);
    if (cached && cached != window) {
        CloseImeCandidateWindowsFor(window, window);
    }
    st->cntCandidateClosed++;
    st->inCommittedUiClose = 0;
}

static void AlignImeCursorForReturn() {
    volatile uint32_t* pStart = reinterpret_cast<volatile uint32_t*>(kImeCursorStart);
    volatile uint32_t* pEnd = reinterpret_cast<volatile uint32_t*>(kImeCursorEnd);
    uint32_t start = *pStart;
    uint32_t end = *pEnd;
    if (end != 0 && start != end) {
        *pStart = end;
    }
}

static bool HasFocusedEditor() {
    ImeFixState* st = State();
    uint32_t editor = st->activeEditor;
    uint32_t kind = st->activeEditorKind;
    if (editor == 0 || (kind != 1 && kind != 2)) {
        return false;
    }
    uint32_t focusedId = *reinterpret_cast<volatile uint32_t*>(kFocusedControlId);
    if (focusedId == 0 || focusedId != st->activeEditorId) {
        return false;
    }
    uint32_t curId = *reinterpret_cast<volatile uint32_t*>(editor + 0x10C);
    if (curId != focusedId) {
        return false;
    }
    if (*reinterpret_cast<volatile uint8_t*>(editor + 0x61) == 0) {
        return false;
    }
    if (kind == 1 && *reinterpret_cast<volatile uint8_t*>(editor + 0x60) == 0) {
        return false;
    }
    return true;
}

static bool FlushActiveEditor() {
    ImeFixState* st = State();
    if (st->inEditorFlush) {
        return false;
    }
    if (!HasFocusedEditor()) {
        return false;
    }
    uint32_t editor = st->activeEditor;
    uint32_t kind = st->activeEditorKind;
    st->inEditorFlush = 1;
    st->cntFlushCalls++;
    if (kind == 1) {
        OrigSingleEditTrampoline(editor);
    } else {
        OrigMultiEditTrampoline(editor);
    }
    st->inEditorFlush = 0;
    return true;
}

static LRESULT ForwardReturnSynchronously(HWND window, UINT origMsg, LPARAM lParam, bool suppressQueuedChar) {
    ImeFixState* st = State();
    if (!window) {
        return 0;
    }

    bool hasRawResultText = GameBufferHasText(kImeResultBuffer);
    if (!HasFocusedEditor() && !hasRawResultText) {
        // User left the edit control (e.g., clicked away); do not hijack Enter in menus/gameplay.
        st->needReturnRepair = 0;
        st->resultSeen = 0;
        st->deferredResultPending = 0;
        st->resultBridgeConsumed = 0;
        return CallOriginalWndProc(window, origMsg, kVK_RETURN, lParam);
    }

    bool pendingResult = (st->deferredResultPending != 0) || hasRawResultText;

    if (pendingResult && !st->resultBridgeConsumed) {
        FlushActiveEditor();
        CloseCommittedImeUi(window);
    }

    if (pendingResult) {
        DispatchNativeIme(kWM_IME_ENDCOMPOSITION, 0, 0);
        RetireNativeCandidateState();
        ApiInvalidateRect(window, nullptr, 0);
        AlignImeCursorForReturn();
    }

    st->needReturnRepair = 0;
    st->resultSeen = 0;
    st->cntEnterRepaired++;

    LRESULT gameKey = CallOriginalWndProc(window, kWM_KEYDOWN, kVK_RETURN, lParam);
    (void)CallOriginalWndProc(window, kWM_CHAR, kVK_RETURN, lParam);

    uint8_t enterFlag = *reinterpret_cast<volatile uint8_t*>(kImeEnterFlag);
    if (enterFlag == 0) {
        DispatchNativeIme(kWM_KEYDOWN, kVK_RETURN, lParam);
        DispatchNativeIme(kWM_CHAR, kVK_RETURN, lParam);
    }
    if (suppressQueuedChar) {
        st->suppressNormalReturnChar = 1;
    }

    FlushActiveEditor();
    st->deferredResultPending = 0;
    st->resultBridgeConsumed = 0;
    ResetGameImeCapture();
    return gameKey;
}

extern "C" LRESULT __stdcall ImeFixWndProc(HWND window, UINT message, WPARAM wParam, LPARAM lParam) {
    ImeFixState* st = State();

    // Respect .cftext (0x07147A40) custom UI IME path without interference
    if (IsCustomCallbackPathActive()) {
        if (message == kWM_IME_STARTCOMPOSITION || message == kWM_IME_COMPOSITION || message == kWM_IME_ENDCOMPOSITION) {
            st->cntCustomPathSkipped++;
        }
        return CallOriginalWndProc(window, message, wParam, lParam);
    }

    // Fast-path bypass during gameplay/combat whenever native IME capture is off:
    // Note that DNF keeps the chat CEdit ID in [0x055ADB00] even after chat closes,
    // while [0x0659063E] (captureFlag) is the authoritative native flag (1 only while
    // an active edit box is accepting IME input; 0 in combat/closed chat).
    bool imeCaptureActive = (*reinterpret_cast<volatile uint8_t*>(kImeFlagCapture) != 0);
    bool hasPendingBridgeState = (st->resultSeen != 0) || (st->deferredResultPending != 0) ||
        (st->needReturnRepair != 0) || (st->imeReturnForwarded != 0) ||
        (st->suppressNormalReturnKeyup != 0) || (st->suppressNormalReturnChar != 0);
    if (!imeCaptureActive && !hasPendingBridgeState) {
        st->compositionActive = 0;
        return CallOriginalWndProc(window, message, wParam, lParam);
    }

    if (message == kWM_IME_STARTCOMPOSITION) {
        st->compositionActive = 1;
        st->resultSeen = 0;
        st->resultCharacterSeen = 0;
        st->deferredResultPending = 0;
        st->cntStartComp++;
    } else if ((message == kWM_KEYDOWN || message == kWM_SYSKEYDOWN) && wParam == kVK_RETURN && st->needReturnRepair) {
        return ForwardReturnSynchronously(window, message, lParam, true);
    } else if (message == kWM_KEYDOWN && wParam == kVK_ESCAPE && !st->compositionActive) {
        st->needReturnRepair = 0;
        st->deferredResultPending = 0;
        st->resultBridgeConsumed = 0;
    }

    // Mark result before calling original WndProc, because it may synchronously
    // trigger WM_CHAR / WM_IME_CHAR or WM_IME_ENDCOMPOSITION back into us.
    if (message == kWM_IME_COMPOSITION && (lParam & kGCS_RESULTSTR)) {
        st->resultSeen = 1;
        st->resultCharacterSeen = 0;
    }

    if (message == kWM_IME_KEYDOWN && wParam == kVK_RETURN && st->needReturnRepair) {
        ForwardReturnSynchronously(window, message, lParam, false);
        st->imeReturnForwarded = 1;
        return 0;
    }

    if (message == kWM_IME_KEYUP && wParam == kVK_RETURN && st->imeReturnForwarded) {
        st->imeReturnForwarded = 0;
        st->suppressNormalReturnKeyup = 1;
        return 0;
    }

    if (message == kWM_KEYUP && wParam == kVK_RETURN) {
        if (st->imeReturnForwarded) {
            st->imeReturnForwarded = 0;
            return CallOriginalWndProc(window, message, wParam, lParam);
        }
        if (st->suppressNormalReturnKeyup) {
            st->suppressNormalReturnKeyup = 0;
            return 0;
        }
    }

    if (message == kWM_CHAR && wParam == kVK_RETURN && st->suppressNormalReturnChar) {
        st->suppressNormalReturnChar = 0;
        return 0;
    }

    LONG endCompositionBytes = (message == kWM_IME_ENDCOMPOSITION)
        ? CompositionStringBytes(window, static_cast<DWORD>(kGCS_COMPSTR))
        : -1;
    bool endCandidateStateActive = (message == kWM_IME_ENDCOMPOSITION) && NativeCandidateStateActive();

    bool deferResultEnd = (message == kWM_IME_ENDCOMPOSITION) &&
        !st->resultCharacterSeen &&
        (st->resultSeen || st->deferredResultPending);

    LRESULT result = deferResultEnd
        ? 0
        : CallOriginalWndProc(window, message, wParam, lParam);

    if (message == kWM_IME_COMPOSITION) {
        if (lParam & kGCS_RESULTSTR) {
            if (st->resultCharacterSeen) {
                st->resultBridgeConsumed = 0;
                st->deferredResultPending = 0;
                st->needReturnRepair = 0;
                st->cntResultWithChar++;
            } else {
                st->cntResultNoChar++;
                LONG resultBytes = CompositionStringBytes(window, static_cast<DWORD>(kGCS_RESULTSTR));
                bool gameResultPresent = GameBufferHasText(kImeResultBuffer);
                if (resultBytes > 0 && !gameResultPresent) {
                    DispatchNativeIme(message, wParam, lParam);
                }
                bool bridgeConsumed = (resultBytes > 0 || gameResultPresent) && FlushActiveEditor();
                st->resultBridgeConsumed = bridgeConsumed ? 1 : 0;
                st->deferredResultPending = (!st->resultCharacterSeen &&
                    (resultBytes > 0 || gameResultPresent || GameBufferHasText(kImeResultBuffer))) ? 1 : 0;
                st->needReturnRepair = (!st->resultCharacterSeen && !bridgeConsumed) ? 1 : 0;
            }
        } else if (lParam & kGCS_COMPSTR) {
            st->compositionActive = 1;
            if (CompositionStringBytes(window, static_cast<DWORD>(kGCS_COMPSTR)) == 0 &&
                NativeCandidateStateActive()) {
                CloseCommittedImeUi(window);
                RetireNativeCandidateState();
                st->compositionActive = 0;
                st->needReturnRepair = 0;
                ApiInvalidateRect(window, nullptr, 0);
            }
        }
    } else if (message == kWM_IME_ENDCOMPOSITION) {
        bool resultWithoutCharacter = (st->resultSeen || st->deferredResultPending) && !st->resultCharacterSeen;
        bool staleCandidateWithoutResult = !resultWithoutCharacter && !st->resultCharacterSeen &&
            (endCompositionBytes <= 0) && endCandidateStateActive;
        bool nativeEndDispatched = false;

        if (staleCandidateWithoutResult) {
            CloseCommittedImeUi(window);
            RetireNativeCandidateState();
            ApiInvalidateRect(window, nullptr, 0);
        }

        if (resultWithoutCharacter && !GameBufferHasText(kImeResultBuffer) && !st->deferredResultPending) {
            DispatchNativeIme(message, wParam, lParam);
            nativeEndDispatched = true;
            CloseCommittedImeUi(window);
        } else if (resultWithoutCharacter) {
            if (st->resultBridgeConsumed) {
                DispatchNativeIme(message, wParam, lParam);
                nativeEndDispatched = true;
                CloseCommittedImeUi(window);
                RetireNativeCandidateState();
            } else {
                HideNativeImeCandidate();
                RetireNativeCandidateState();
            }
        }

        if (resultWithoutCharacter) {
            if (!nativeEndDispatched) {
                HWND cached = CachedImeHwnd();
                CloseImeCandidateWindowsFor(window, cached ? cached : window);
                if (cached && cached != window) {
                    CloseImeCandidateWindowsFor(window, window);
                }
            }
            ApiInvalidateRect(window, nullptr, 0);
        }

        st->compositionActive = 0;
        st->resultSeen = 0;
        st->needReturnRepair = resultWithoutCharacter ? 1 : 0;
        st->resultCharacterSeen = 0;
        st->imeReturnForwarded = 0;
        st->suppressNormalReturnKeyup = 0;
        st->suppressNormalReturnChar = 0;
    }

    if (message == kWM_CHAR || message == kWM_IME_CHAR) {
        if (st->resultSeen) {
            st->resultCharacterSeen = 1;
            st->needReturnRepair = 0;
        } else if (st->compositionActive && wParam >= 0x80) {
            st->needReturnRepair = 1;
        }
    }

    return result;
}

// Active editor lifecycle tracking (called from CEdit / CMultiLineEdit Process & CControl::~CControl)
static void __fastcall RecordEditor(uint32_t editor, uint32_t kind) {
    if (editor == 0) {
        return;
    }
    uint32_t focusedId = *reinterpret_cast<volatile uint32_t*>(kFocusedControlId);
    if (focusedId == 0) {
        return;
    }
    uint32_t myId = *reinterpret_cast<volatile uint32_t*>(editor + 0x10C);
    if (myId != focusedId) {
        return;
    }
    if (*reinterpret_cast<volatile uint8_t*>(editor + 0x61) == 0) {
        return;
    }
    if (kind == 1 && *reinterpret_cast<volatile uint8_t*>(editor + 0x60) == 0) {
        return;
    }
    ImeFixState* st = State();
    st->activeEditor = editor;
    st->activeEditorId = myId;
    st->activeEditorKind = kind;
}

static void __fastcall OnSingleEdit(uint32_t editor) {
    RecordEditor(editor, 1);
}

static void __fastcall OnMultiEdit(uint32_t editor) {
    RecordEditor(editor, 2);
}

static void __fastcall OnControlDestroy(uint32_t ctrl) {
    if (ctrl == 0) {
        return;
    }
    ImeFixState* st = State();
    if (st->activeEditor == ctrl) {
        st->activeEditor = 0;
        st->activeEditorId = 0;
        st->activeEditorKind = 0;
        st->cntDestroyCleared++;
    }
}

extern "C" __declspec(naked) void __fastcall OrigSingleEditTrampoline(uint32_t /*editor*/) {
    __asm {
        push ebp
        mov ebp, esp
        push -1
        push 0x0385B7E5
        ret
    }
}

extern "C" __declspec(naked) void __fastcall OrigMultiEditTrampoline(uint32_t /*editor*/) {
    __asm {
        push ebp
        mov ebp, esp
        push -1
        push 0x0385E8B5
        ret
    }
}

extern "C" __declspec(naked) void HookSingleEditProcess() {
    __asm {
        pushfd
        push eax
        push ecx
        push edx
        call OnSingleEdit
        pop edx
        pop ecx
        pop eax
        popfd
        push ebp
        mov ebp, esp
        push -1
        push 0x0385B7E5
        ret
    }
}

extern "C" __declspec(naked) void HookMultiEditProcess() {
    __asm {
        pushfd
        push eax
        push ecx
        push edx
        call OnMultiEdit
        pop edx
        pop ecx
        pop eax
        popfd
        push ebp
        mov ebp, esp
        push -1
        push 0x0385E8B5
        ret
    }
}

extern "C" __declspec(naked) void HookControlDestroy() {
    __asm {
        pushfd
        push eax
        push ecx
        push edx
        call OnControlDestroy
        pop edx
        pop ecx
        pop eax
        popfd
        push ebp
        mov ebp, esp
        push -1
        push 0x038285A5
        ret
    }
}
