package dnfbridge

import (
	"crypto/rand"
	"errors"
	"math/big"
)

// randomBeadCardIndex returns a uniformly random index in [0, n).
func randomBeadCardIndex(n int) (int, error) {
	if n <= 0 {
		return 0, errors.New("dnfbridge: bead card count must be positive")
	}
	idx, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0, err
	}
	return int(idx.Int64()), nil
}

// chooseBeadCard picks one card from the pool; duplicate entries keep their weight.
func chooseBeadCard(cards []int64, pick func(int) (int, error)) (int64, error) {
	switch len(cards) {
	case 0:
		return 0, nil
	case 1:
		return cards[0], nil
	}
	if pick == nil {
		return 0, errors.New("dnfbridge: pick function is nil")
	}
	idx, err := pick(len(cards))
	if err != nil {
		return 0, err
	}
	if idx < 0 || idx >= len(cards) {
		return 0, errors.New("dnfbridge: pick index out of range")
	}
	return cards[idx], nil
}
