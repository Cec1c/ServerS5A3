package alignedcmd

import "time"

// Values are resolved from the server PVF, never from instance Extra or packets.
// CompoundRate uses 100 = 1% additive (scaled by 10 onto the 100000 probability scale);
// AddWeight uses the legacy 100000 additive probability scale.
type UpgradeEquippedBonus struct {
	Slot         int16
	CompoundRate int
	AddWeight    int
	GoldDiscount int
	ExpiresAt    time.Time
}

type UpgradeEquippedBonusResolver func(itemID int64) (UpgradeEquippedBonus, error)
