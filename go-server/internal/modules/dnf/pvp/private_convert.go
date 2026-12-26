package pvp

const (
	PrivateConvertProgressKey          = "pvp_private_convert_progress"
	PrivateConvertedKey                = "pvp_private_converted"
	PrivateConvertedAtKey              = "pvp_private_converted_at"
	PrivateConvertMailIDKey            = "pvp_private_convert_mail_id"
	DefaultPrivateConvertTarget uint32 = 20
)

// AdvancePrivateConvertProgress advances the private-character conversion
// counter only for ordinary daily duel tiers. The operation is idempotent at
// the target and never mutates the map for converted or non-private roles.
func AdvancePrivateConvertProgress(stats map[string]int64, tier int, target uint32) (cur, max uint32, advanced, reachedNow bool) {
	if target == 0 {
		target = DefaultPrivateConvertTarget
	}
	max = target
	if stats == nil || stats[PrivateCharacterKey] != 1 || stats[PrivateConvertedKey] == 1 || tier < 0 || tier > 2 {
		return clampPrivateConvertProgress(stats, max), max, false, false
	}
	value := stats[PrivateConvertProgressKey]
	if value < 0 {
		value = 0
	}
	if value > int64(target) {
		value = int64(target)
	}
	cur = uint32(value)
	if cur >= target {
		stats[PrivateConvertProgressKey] = int64(target)
		return target, max, false, false
	}
	cur++
	stats[PrivateConvertProgressKey] = int64(cur)
	return cur, max, true, cur == target
}

func clampPrivateConvertProgress(stats map[string]int64, max uint32) uint32 {
	if stats == nil {
		return 0
	}
	v := stats[PrivateConvertProgressKey]
	if v < 0 {
		return 0
	}
	if v > int64(max) {
		return max
	}
	return uint32(v)
}
