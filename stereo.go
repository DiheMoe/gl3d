package gl3d

import "math"

// intensityPan 返回 MPEG-1 intensity stereo 的增益对 (kl, kr):
// t = tan(pos·π/12),kl = t/(1+t),kr = 1/(1+t)。
func intensityPan(pos int) (float64, float64) {
	t := math.Tan(float64(pos) * math.Pi / 12)
	return t / (1 + t), 1 / (1 + t)
}

// intensity stereo 的增益每个带取一次。两张表在 init 时按公式算好,带里不再调用
// math.Tan 与 math.Pow。
var (
	intensityPans [7][2]float64 // MPEG-1 位置 0..6 的 (kl, kr)
	intensityLSF  [65]float64   // LSF 的 2^(−e/4),e = ((位置+1)>>1) << (scalefac_compress&1),至多 64
)

func init() {
	for pos := range intensityPans {
		intensityPans[pos][0], intensityPans[pos][1] = intensityPan(pos)
	}
	for e := range intensityLSF {
		intensityLSF[e] = math.Pow(2, -float64(e)/4)
	}
}

// msStereo 就地对一对声道做 M/S 变换:l'=(l+r)/√2,r'=(l−r)/√2。
func msStereo(l, r []float64) {
	inv := 1 / math.Sqrt2
	r = r[:len(l)]
	for i := range l {
		m, s := l[i], r[i]
		l[i] = (m + s) * inv
		r[i] = (m - s) * inv
	}
}

// processStereo 处理一个 granule 的双声道谱线(反量化之后、IMDCT 之前)。
// intensity stereo 时右声道的 scalefactor 携带位置。MPEG-1 为 0..6(7 起为
// 该带不做 intensity 的哨兵)。LSF 为幂次表,scalefacCompress&1 选表,-1 为
// 不做哨兵。按 ISO 13818-3 2.4.3.2,LSF 的位置取该带 slen 能表示的最大值时非法。
// 最高带不传 scf,沿用下面一带(短块为同一窗口)的位置。下面一带不在
// intensity 区时,本实现仍取其 scalefactor,与 FFmpeg、mpg123 相同。ISO 11172-3
// 与 13818-3 都没有规定这种情形,dist10 让最高带不做 intensity,minimp3 取居中的
// 位置。MS 只作用于 intensity 界限以下的带与非法位置带。intensity 带不做 MS,
// 也就不乘 MS 的 1/√2。本实现的 1/√2 只在 msStereo 中施加,不做 MS 的带无需补偿。
// transmitted 为 0 说明右声道的 scalefactor 出错被置零,没有 intensity 位置可用,
// 所以各带都按界限以下处理。两个声道中序号不小于 nz 的谱线全为零,处理之后仍然如此。
func processStereo(h *frameHeader, giR *granuleInfo, bm *bandMap, scfRight []int, transmitted, nz int, l, r *[576]float64) {
	if h.channelMode != modeJointStereo {
		return
	}
	ms := h.modeExt&2 != 0
	if h.modeExt&1 == 0 {
		if ms {
			msStereo(l[:nz], r[:nz])
		}
		return
	}

	// intensity 界限:右声道最后一个非零带。短块带逐窗口确定,LSF 这样做是
	// ISO 13818-3 2.4.3.2 的规定。按同一节的说法 MPEG-1 不逐窗口确定,但 FFmpeg、
	// mpg123 与 dist10 都逐窗口确定,本实现与它们相同。长块带(含混合块的长部)
	// 只在三个窗口的短块带全为零时才可能进入 intensity 区。
	maxShort := [3]int{-1, -1, -1}
	maxLong := -1
	for b := 0; b < bm.scfLen; b++ {
		lo, hi := bm.sfbStart[b], bm.sfbStart[b+1]
		for i := lo; i < hi; i++ {
			if r[i] != 0 {
				if w := bm.bandWin[b]; w >= 0 {
					maxShort[w] = b
				} else {
					maxLong = b
				}
				break
			}
		}
	}
	if maxShort != [3]int{-1, -1, -1} {
		maxLong = bm.scfLen
	}
	belowBound := func(b int) bool {
		if w := bm.bandWin[b]; w >= 0 {
			return b <= maxShort[w]
		}
		return b <= maxLong
	}

	maxPos := 64
	if h.version == mpeg1 {
		maxPos = 7
	}
	for b := 0; b < bm.scfLen; b++ {
		lo, hi := bm.sfbStart[b], bm.sfbStart[b+1]
		if transmitted == 0 || belowBound(b) {
			if ms {
				msStereo(l[lo:hi], r[lo:hi])
			}
			continue
		}
		// 最高带不传 scalefactor,沿用下面一带(短块为同一窗口)的位置,
		// 非法位置也沿用
		src := b
		if b >= transmitted {
			src = b - 1
			if bm.bandWin[b] >= 0 {
				src = b - 3
			}
		}
		ipos := scfRight[src]
		if ipos < 0 || ipos >= maxPos {
			// 位置非法(LSF 为全 1 哨兵 -1)时该带不做 intensity
			if ms {
				msStereo(l[lo:hi], r[lo:hi])
			}
			continue
		}
		var kl, kr float64
		if h.version == mpeg1 {
			kl, kr = intensityPans[ipos][0], intensityPans[ipos][1]
		} else {
			kl, kr = 1, intensityLSF[((ipos+1)>>1)<<(giR.scalefacCompress&1)]
			if ipos&1 != 0 {
				kl, kr = kr, 1
			}
		}
		for i := lo; i < hi; i++ {
			r[i] = l[i] * kr
			l[i] = l[i] * kl
		}
	}
}
