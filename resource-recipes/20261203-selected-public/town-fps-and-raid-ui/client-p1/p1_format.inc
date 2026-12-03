// x86 cdecl call sites 026B945B and 026BA1C8. Capacity is in bytes.
// A rejected fast path has made no writes and retains every variadic argument.
extern "C" __declspec(naked) long __cdecl FormatName(
    wchar_t*, unsigned, const wchar_t*, ...)
{
    __asm {
        cmp  dword ptr [esp + 8], 128
        jne  original
        mov  eax, [esp + 4]                 // Destination
        test eax, eax
        jz   original
        mov  edx, [esp + 12]                // Decoded format
        test edx, edx
        jz   original
        cmp  word ptr [edx], 0025h
        jne  original
        cmp  word ptr [edx + 2], 0073h
        jne  original
        cmp  word ptr [edx + 4], 0
        jne  original

        // Include the terminator in both overlap tests.
        cmp  edx, eax
        jb   format_below
        sub  edx, eax
        cmp  edx, 128
        jb   original
        jmp  read_source
    format_below:
        mov  ecx, eax
        sub  ecx, edx
        cmp  ecx, 6
        jb   original

    read_source:
        mov  edx, [esp + 16]
        test edx, edx
        jz   original
        cmp  edx, eax
        jb   find_length
        mov  ecx, edx
        sub  ecx, eax
        cmp  ecx, 128
        jb   original
    find_length:
        xor  ecx, ecx
    next_unit:
        cmp  word ptr [edx + ecx * 2], 0
        je   copy_name
        inc  ecx
        cmp  ecx, 63
        jb   next_unit
        jmp  original

    copy_name:
        inc  ecx                            // Copy the terminating UTF-16 unit.
        push esi
        mov  esi, edx
        cmp  edx, eax
        jae  disjoint
        lea  edx, [edx + ecx * 2]
        cmp  edx, eax
        jbe  disjoint
        pop  esi
        jmp  original
    disjoint:
        push edi
        mov  edi, eax
        rep  movsw
        pop  edi
        pop  esi
        xor  eax, eax                       // S_OK
        ret
    original:
        mov  eax, 008EF130h
        jmp  eax
    }
}
