package repository

import "strings"

const (
	PVFInitialEquipmentSource        = "pvf_create_equipment_list"
	PVPPrivateInitialEquipmentSource = "pvf_pvp_private_create_equipment_list"
)

// IsPVFInitialEquipmentSource identifies both the legacy and private-character
// initial equipment markers. The source is persisted in several projections,
// so all consumers must use the same normalized comparison.
func IsPVFInitialEquipmentSource(source string) bool {
	source = strings.TrimSpace(source)
	return strings.EqualFold(source, PVFInitialEquipmentSource) ||
		strings.EqualFold(source, PVPPrivateInitialEquipmentSource)
}

func IsPVFInitialEquipmentSourceLegacy(source string) bool {
	return strings.EqualFold(strings.TrimSpace(source), PVFInitialEquipmentSource)
}

func IsPVPPrivateInitialEquipmentSource(source string) bool {
	return strings.EqualFold(strings.TrimSpace(source), PVPPrivateInitialEquipmentSource)
}
