package disjoint

import "math"

// AdditionalConst describes one system disjoint rarity row.
type AdditionalConst struct {
	GreatDivisor  float64
	NormalDivisor float64
	GreatChance   float64
}

// ParseAdditional preserves disabled rows so both machines use the same rarity indices.
func ParseAdditional(values []int64) [][]uint32 {
	out := make([][]uint32, 0)
	for offset := 0; offset < len(values); {
		count := int(values[offset])
		offset++
		if count < 0 || count > len(values)-offset {
			return nil
		}
		row := make([]uint32, 0, count)
		for _, value := range values[offset : offset+count] {
			if value > 0 && value <= math.MaxUint32 {
				row = append(row, uint32(value))
			}
		}
		offset += count
		out = append(out, row)
	}
	return out
}

// Constants follow the counted item rows: a disabled rarity has one zero
// placeholder, an enabled rarity has four values. Use the item rows rather
// than guessing from the remaining length (there can be multiple zero rows).
func ParseAdditionalConsts(values []float64, rows [][]uint32) []AdditionalConst {
	out := make([]AdditionalConst, len(rows))
	offset := 0
	for row, items := range rows {
		width := 1
		if len(items) > 0 {
			width = 4
		}
		if len(values)-offset < width {
			return nil
		}
		for _, value := range values[offset : offset+width] {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return nil
			}
		}
		if width == 4 {
			out[row] = AdditionalConst{GreatDivisor: values[offset], NormalDivisor: values[offset+1], GreatChance: values[offset+2]}
		}
		offset += width
	}
	if offset != len(values) {
		return nil
	}
	return out
}
