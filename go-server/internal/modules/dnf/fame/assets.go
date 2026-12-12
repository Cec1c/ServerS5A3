package fame

import (
	"bytes"
	_ "embed"
	"image"
	"image/draw"
	"image/png"
	"sync"
)

//go:embed assets/leaderboard.html
var LeaderboardHTML []byte

//go:embed assets/badge_0.png
var badge0PNG []byte

//go:embed assets/badge_1.png
var badge1PNG []byte

//go:embed assets/badge_2.png
var badge2PNG []byte

//go:embed assets/badge_3.png
var badge3PNG []byte

//go:embed assets/badge_4.png
var badge4PNG []byte

//go:embed assets/badge_5.png
var badge5PNG []byte

//go:embed assets/badge_6.png
var badge6PNG []byte

//go:embed assets/capacity_level.png
var tgpCapacitySheetPNG []byte

var rankBadgePNGs = [7][]byte{
	badge0PNG,
	badge1PNG,
	badge2PNG,
	badge3PNG,
	badge4PNG,
	badge5PNG,
	badge6PNG,
}

var tgpMedalRects = [7]image.Rectangle{
	image.Rect(29, 455, 114, 528),
	image.Rect(132, 452, 210, 529),
	image.Rect(232, 452, 310, 529),
	image.Rect(332, 452, 410, 528),
	image.Rect(428, 452, 513, 536),
	image.Rect(528, 452, 613, 536),
	image.Rect(629, 451, 714, 536),
}

// 8 base-class groups x 7 tier rects from TGP capacity_level.cfg:
// 0=鬼剑士, 1=格斗家, 2=神枪手, 3=魔法师, 4=圣职者, 5=暗夜使者, 6=守护者, 7=魔枪士
var tgpClassRects = [8][7]image.Rectangle{
	{image.Rect(50, 17, 91, 58), image.Rect(150, 17, 191, 58), image.Rect(250, 17, 291, 58), image.Rect(350, 17, 391, 58), image.Rect(450, 17, 491, 58), image.Rect(550, 17, 591, 58), image.Rect(651, 17, 692, 58)},
	{image.Rect(52, 80, 90, 117), image.Rect(152, 80, 190, 117), image.Rect(252, 80, 290, 117), image.Rect(352, 80, 390, 117), image.Rect(452, 80, 490, 117), image.Rect(552, 80, 590, 117), image.Rect(653, 80, 691, 117)},
	{image.Rect(50, 242, 93, 274), image.Rect(150, 242, 193, 274), image.Rect(250, 242, 293, 274), image.Rect(350, 242, 393, 274), image.Rect(450, 242, 493, 274), image.Rect(550, 242, 593, 274), image.Rect(651, 242, 694, 274)},
	{image.Rect(52, 183, 90, 219), image.Rect(152, 183, 190, 219), image.Rect(252, 183, 290, 219), image.Rect(352, 183, 390, 219), image.Rect(452, 183, 490, 219), image.Rect(552, 183, 590, 219), image.Rect(653, 183, 691, 219)},
	{image.Rect(50, 352, 91, 387), image.Rect(150, 352, 191, 387), image.Rect(250, 352, 291, 387), image.Rect(350, 352, 391, 387), image.Rect(450, 352, 491, 387), image.Rect(550, 352, 591, 387), image.Rect(651, 352, 692, 387)},
	{image.Rect(54, 133, 88, 167), image.Rect(154, 133, 188, 167), image.Rect(254, 133, 288, 167), image.Rect(354, 133, 388, 167), image.Rect(452, 133, 486, 167), image.Rect(554, 133, 588, 167), image.Rect(655, 133, 689, 167)},
	{image.Rect(54, 297, 88, 338), image.Rect(154, 297, 188, 338), image.Rect(254, 297, 288, 338), image.Rect(354, 297, 388, 338), image.Rect(454, 297, 488, 338), image.Rect(554, 297, 588, 338), image.Rect(655, 297, 689, 338)},
	{image.Rect(51, 398, 91, 437), image.Rect(151, 398, 191, 437), image.Rect(250, 398, 290, 437), image.Rect(351, 398, 391, 437), image.Rect(451, 398, 491, 437), image.Rect(551, 398, 591, 437), image.Rect(652, 398, 692, 437)},
}

var jobToTGPClass = [15]int{0, 1, 2, 3, 4, 2, 5, 1, 3, 0, 3, 0, 6, 7, 4}

var (
	tgpSheetOnce  sync.Once
	tgpSheetImg   image.Image
	tgpBadgeCache sync.Map // key: (cls<<4)|rank -> []byte
)

func loadTGPSheet() image.Image {
	tgpSheetOnce.Do(func() {
		if img, err := png.Decode(bytes.NewReader(tgpCapacitySheetPNG)); err == nil {
			tgpSheetImg = img
		}
	})
	return tgpSheetImg
}

// BadgeClassGroup maps DNF90 base job ID (0..14) to the 8 TGP class emblem groups (0..7).
func BadgeClassGroup(job int) int {
	if job < 0 || job >= len(jobToTGPClass) {
		return 0
	}
	return jobToTGPClass[job]
}

// BadgePNG returns the embedded 85x85 authentic TGP rank badge PNG for rank index 0..6.
func BadgePNG(rank int) ([]byte, bool) {
	if rank < 0 || rank >= len(rankBadgePNGs) {
		return nil, false
	}
	return rankBadgePNGs[rank], true
}

// BadgePNGForJob returns the 85x85 authentic TGP rank medal composited with the character's
// glowing base-class emblem for rank index 0..6 and DNF90 base job ID.
func BadgePNGForJob(rank int, job int) ([]byte, bool) {
	if rank < 0 || rank >= len(rankBadgePNGs) {
		return nil, false
	}
	cls := BadgeClassGroup(job)
	if cls == 0 {
		return rankBadgePNGs[rank], true
	}
	key := (cls << 4) | rank
	if cached, ok := tgpBadgeCache.Load(key); ok {
		return cached.([]byte), true
	}
	sheet := loadTGPSheet()
	if sheet == nil {
		return rankBadgePNGs[rank], true
	}

	canvas := image.NewNRGBA(image.Rect(0, 0, 85, 85))
	mr := tgpMedalRects[rank]
	mx := (85 - mr.Dx()) / 2
	my := mr.Min.Y - 451
	draw.Draw(canvas, image.Rect(mx, my, mx+mr.Dx(), my+mr.Dy()), sheet, mr.Min, draw.Over)

	ir := tgpClassRects[cls][rank]
	ix := 20 + (44-ir.Dx())/2
	iy := 13 + (44-ir.Dy())/2
	draw.Draw(canvas, image.Rect(ix, iy, ix+ir.Dx(), iy+ir.Dy()), sheet, ir.Min, draw.Over)

	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return rankBadgePNGs[rank], true
	}
	out := buf.Bytes()
	tgpBadgeCache.Store(key, out)
	return out, true
}
