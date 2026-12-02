package gl3d

import "math"

// IMDCT、加窗、重叠相加、频谱反相与抗混叠蝶形。IMDCT 用快速算法,结果与
// ISO 11172-3 的定义式相差在浮点舍入之内。各表在 init 时由定义公式生成,源码不含大
// 字面量表。
//
// n 点输入的 IMDCT 是一个 n 点 DCT-IV 的重排。记 c[m] = Σ_k x[k]·cos(α(k+½)),
// α = π/n·(m+½),输出 y 的前 n/2 点是 c 的后半,其余 3n/2 点是 c 的镜像取负(见
// imdctFold)。DCT-IV 再分两步降到 n/2 点的 DCT-III。第一步用
// 2cos(α/2)·cos(α(k+½)) = cos(αk) + cos(α(k+1)),得 c[m] = d[m] / (2cos(α/2)),
// 其中 d 是 u[k] = x[k] + x[k−1] 的 n 点 DCT-III。第二步把 u 按下标奇偶分开。偶数项
// 直接是 n/2 点的 DCT-III。奇数项再做一次相邻求和,结果的 n/2 点 DCT-III 除以 2cos(α)
// 就是奇数项的贡献。第一步的除数与窗逐点相乘,合并在 imdctWin36 与 imdctWin12 里。
//
// 多相滤波器组要求奇数子带的奇数时隙取负(频谱反相)。这个符号也并进窗表:奇数子带用
// 奇数点取负的那一份。重叠部分带着这个符号存放,下一块相加时不用再处理。

var (
	mdctWindows [4][36]float64 // 0=正常 1=起始 2=短(占位不用) 3=结束
	shortWindow [12]float64    // sin(π/12 (i+½))
	aliasCS     [8]float64
	aliasCA     [8]float64

	// 第一个下标是子带号的奇偶。奇数子带的表在奇数点上取负
	imdctWin36   [2][4][36]float64 // 窗乘以 ±1/(2cos(π/36·(m+½))),m 是该输出点对应的 c 下标
	imdctWin12   [2][12]float64    // 短窗乘以 ±1/(2cos(π/12·(m+½)))
	imdctOddDiv9 [9]float64        // 1/(2cos(π/18·(m+½)))
	imdctOddDiv3 [3]float64        // 1/(2cos(π/6·(m+½)))

	cos10 = math.Cos(math.Pi / 18)
	cos20 = math.Cos(math.Pi / 9)
	cos40 = math.Cos(2 * math.Pi / 9)
	cos50 = math.Cos(5 * math.Pi / 18)
	cos70 = math.Cos(7 * math.Pi / 18)
	cos80 = math.Cos(4 * math.Pi / 9)
	sin60 = math.Sqrt(3) / 2
)

func init() {
	for i := 0; i < 12; i++ {
		shortWindow[i] = math.Sin(math.Pi / 12 * (float64(i) + 0.5))
	}
	for i := 0; i < 36; i++ {
		n := math.Sin(math.Pi / 36 * (float64(i) + 0.5))
		mdctWindows[0][i] = n
		switch {
		case i < 18:
			mdctWindows[1][i] = n
		case i < 24:
			mdctWindows[1][i] = 1
		case i < 30:
			mdctWindows[1][i] = math.Sin(math.Pi / 12 * (float64(i-18) + 0.5))
		}
	}
	// 结束块窗是起始块窗的时间镜像,须在起始块窗填完后进行
	for i := 0; i < 36; i++ {
		mdctWindows[3][i] = mdctWindows[1][35-i]
	}
	// ci 取自 ISO 11172-3 Table B.9(负值)。cs = 1/√(1+ci²),ca = ci·cs
	ci := [8]float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037}
	for i, c := range ci {
		cs := 1 / math.Sqrt(1+c*c)
		aliasCS[i] = cs
		aliasCA[i] = c * cs
	}
	for parity := 0; parity < 2; parity++ {
		sign := func(i int) float64 {
			if parity == 1 && i%2 == 1 {
				return -1
			}
			return 1
		}
		for i := 0; i < 36; i++ {
			f := sign(i) * imdctFold(i, 18)
			for wt := range imdctWin36[parity] {
				imdctWin36[parity][wt][i] = mdctWindows[wt][i] * f
			}
		}
		for i := 0; i < 12; i++ {
			imdctWin12[parity][i] = shortWindow[i] * sign(i) * imdctFold(i, 6)
		}
	}
	for m := range imdctOddDiv9 {
		imdctOddDiv9[m] = 1 / (2 * math.Cos(math.Pi/18*(float64(m)+0.5)))
	}
	for m := range imdctOddDiv3 {
		imdctOddDiv3[m] = 1 / (2 * math.Cos(math.Pi/6*(float64(m)+0.5)))
	}
}

// imdctFold 返回 n 点输入的 IMDCT 第 i 个输出与 DCT-III 输出 d 之间的系数,也就是
// y[i] = imdctFold(i, n)·d[m]。前 n/2 个输出取 m = n/2+i,符号为正。其后 3n/2 个输出
// 符号为负,m 先从 n−1 降到 0,再从 0 升到 n/2−1。
func imdctFold(i, n int) float64 {
	m, sign := n/2+i, 1.0
	switch {
	case i >= 3*n/2:
		m, sign = i-3*n/2, -1
	case i >= n/2:
		m, sign = 3*n/2-1-i, -1
	}
	return sign / (2 * math.Cos(math.Pi/float64(2*n)*(float64(m)+0.5)))
}

// imdct36 对一个子带做 18 输入、36 输出的 IMDCT,乘上 win 里合并了窗的系数。前 18 点
// 与 ov 重叠相加,第 j 点写入 out[32j]。后 18 点存回 ov。win 是 imdctWin36 的一行。
//
// 中间两段是同一个 9 点 DCT-III,g[m] = Σ_j a[j]·cos(jθ),θ = π/9·(m+½),先后作用于
// 偶数项 a 与奇数项 v。m 与 8−m 的 θ 互补,j 为偶数的项在两处相同,j 为奇数的项相反,
// 所以只算 m = 0..4,再按和与差合并。j 是 3 的倍数时余弦只取 0、±½、±1 或 ±√3/2。其余
// 的项在 m = 0、2、3 处用到的三个余弦满足 cos20° = cos40° + cos80° 与
// cos10° = cos50° + cos70°,所以这三个输出可以写成三个乘积的两两之差。这两段没有提成
// 函数,因为提出来以后无论传数组还是传标量,都比写在一起慢一成以上。
func imdct36(x *[18]float64, win *[36]float64, out []float64, ov *[18]float64) {
	out = out[:17*32+1]
	// u[k] = x[k] + x[k−1]。a[j] = u[2j],v[j] = u[2j+1] + u[2j−1]
	u1, u3, u5 := x[1]+x[0], x[3]+x[2], x[5]+x[4]
	u7, u9, u11 := x[7]+x[6], x[9]+x[8], x[11]+x[10]
	u13, u15, u17 := x[13]+x[12], x[15]+x[14], x[17]+x[16]
	a0, a1, a2 := x[0], x[2]+x[1], x[4]+x[3]
	a3, a4, a5 := x[6]+x[5], x[8]+x[7], x[10]+x[9]
	a6, a7, a8 := x[12]+x[11], x[14]+x[13], x[16]+x[15]
	v0, v1, v2 := u1, u3+u1, u5+u3
	v3, v4, v5 := u7+u5, u9+u7, u11+u9
	v6, v7, v8 := u13+u11, u15+u13, u17+u15

	var ev, od [9]float64
	{
		t := a0 + 0.5*a6
		e := a0 - a6
		m := a2 - a4 - a8
		p := cos20 * (a2 + a4)
		q := cos80 * (a4 - a8)
		r := cos40 * (a2 + a8)
		e0, e1, e2, e3 := t+p-q, e+0.5*m, t+r-p, t+q-r
		h := sin60 * a3
		p = cos10 * (a1 + a5)
		q = cos70 * (a5 - a7)
		r = cos50 * (a1 + a7)
		o0, o1, o2, o3 := p-q+h, sin60*(a1-a5-a7), r-q-h, p-r-h
		ev[0], ev[8] = e0+o0, e0-o0
		ev[1], ev[7] = e1+o1, e1-o1
		ev[2], ev[6] = e2+o2, e2-o2
		ev[3], ev[5] = e3+o3, e3-o3
		ev[4] = e - m
	}
	{
		t := v0 + 0.5*v6
		e := v0 - v6
		m := v2 - v4 - v8
		p := cos20 * (v2 + v4)
		q := cos80 * (v4 - v8)
		r := cos40 * (v2 + v8)
		e0, e1, e2, e3 := t+p-q, e+0.5*m, t+r-p, t+q-r
		h := sin60 * v3
		p = cos10 * (v1 + v5)
		q = cos70 * (v5 - v7)
		r = cos50 * (v1 + v7)
		o0, o1, o2, o3 := p-q+h, sin60*(v1-v5-v7), r-q-h, p-r-h
		od[0], od[8] = e0+o0, e0-o0
		od[1], od[7] = e1+o1, e1-o1
		od[2], od[6] = e2+o2, e2-o2
		od[3], od[5] = e3+o3, e3-o3
		od[4] = e - m
	}
	// d[m] = ev[m] + o,d[17−m] = ev[m] − o。前 18 点用 d[9..17],后 18 点用 d[0..8]
	for m := 0; m < 9; m++ {
		o := od[m] * imdctOddDiv9[m]
		hi, lo := ev[m]-o, ev[m]+o
		out[(8-m)*32] = hi*win[8-m] + ov[8-m]
		out[(9+m)*32] = hi*win[9+m] + ov[9+m]
		ov[8-m] = lo * win[26-m]
		ov[9+m] = lo * win[27+m]
	}
}

// imdctShort 对一个短块子带的三个窗口各做 6 输入、12 输出的 IMDCT,乘上 win 里合并了
// 短窗的系数。x 是频主序三元组布局,窗口 w 的第 m 条谱线在 x[w+3m]。三个窗口依次相隔
// 6 点,第一个从第 6 点开始,所以 36 点里前 6 点与后 6 点为零。前 18 点与 ov 重叠相加,
// 第 j 点写入 out[32j]。后 18 点存回 ov。win 是 imdctWin12 的一行。
func imdctShort(x *[18]float64, win *[12]float64, out []float64, ov *[18]float64) {
	out = out[:17*32+1]
	var y [3][12]float64
	for w := 0; w < 3; w++ {
		x0, x1, x2, x3, x4, x5 := x[w], x[w+3], x[w+6], x[w+9], x[w+12], x[w+15]
		a0, a1, a2 := x0, x2+x1, x4+x3
		u1, u3, u5 := x1+x0, x3+x2, x5+x4
		v0, v1, v2 := u1, u3+u1, u5+u3
		// 3 点 DCT-III:角度为 30°、90°、150° 的倍数
		ev := [3]float64{a0 + 0.5*a2 + sin60*a1, a0 - a2, a0 + 0.5*a2 - sin60*a1}
		od := [3]float64{v0 + 0.5*v2 + sin60*v1, v0 - v2, v0 + 0.5*v2 - sin60*v1}
		yw := &y[w]
		for m := 0; m < 3; m++ {
			o := od[m] * imdctOddDiv3[m]
			hi, lo := ev[m]-o, ev[m]+o
			yw[2-m] = hi * win[2-m]
			yw[3+m] = hi * win[3+m]
			yw[8-m] = lo * win[8-m]
			yw[9+m] = lo * win[9+m]
		}
	}
	for i := 0; i < 6; i++ {
		out[i*32] = ov[i]
		out[(6+i)*32] = y[0][i] + ov[6+i]
		out[(12+i)*32] = y[0][6+i] + y[1][i] + ov[12+i]
		ov[i] = y[1][6+i] + y[2][i]
		ov[6+i] = y[2][6+i]
		ov[12+i] = 0
	}
}

// antialias 对最低的 n 个子带边界做蝶形抗混叠。第 b 个边界在子带 b 上端 8 条谱线与子带
// b+1 下端 8 条谱线之间做蝶形(bu' = bu·cs − bd·ca,bd' = bd·cs + bu·ca)。
func antialias(spec *[576]float64, n int) {
	for b := 0; b < n; b++ {
		s := (*[36]float64)(spec[b*18 : b*18+36])
		for i := 0; i < 8; i++ {
			u := s[18+i] // 下一子带下端(bd)
			d := s[17-i] // 当前子带上端(bu)
			s[18+i] = u*aliasCS[i] + d*aliasCA[i]
			s[17-i] = d*aliasCS[i] - u*aliasCA[i]
		}
	}
}

// channelState 是单声道的 IMDCT 重叠状态。
type channelState struct {
	overlap [32][18]float64 // 奇数子带的奇数点带着频谱反相的负号
	live    int             // overlap 中序号不小于 live 的子带全为零
}

// reorderShortPart 把短块区域的谱线从带交错布局([带][窗][频])重排为频主序
// 三元组([频][窗]):des = sfb_start*3 + freq*3 + window,imdctShort 以
// x[w + 3m] 读取。短块区之下(混合块的长块区)原样复制。
func reorderShortPart(dst, src *[576]float64, bm *bandMap) {
	base := bm.shortBands[0].posA
	copy(dst[:base], src[:base])
	for _, b := range bm.shortBands {
		for f := 0; f < b.width; f++ {
			for w := 0; w < 3; w++ {
				dst[base+b.freqBase*3+f*3+w] = src[b.posA+w*b.width+f]
			}
		}
	}
}

// imdctBlock 把一个声道的 576 条谱线变为 576 个子带时域采样,写入 out。out 按时隙
// 排列,第 j 个时隙的 32 个子带采样在 out[32j:32j+32],正好是合成滤波器组的一列输入。
// spec 中序号不小于 nz 的谱线必须为零。blockType 不为 2 时 spec 被就地抗混叠,调用后
// 不再保留原值。blockType:0 长、1 起始、2 短、3 结束。nLongSubbands 是混合块
// (mixed_block_flag 置位)中用正常窗变换的最低子带数,恒为 2,0 表示不是混合块。
// 短块时这 nLongSubbands 个子带走长块路径,起始与结束块时只换成正常窗。
// blockType 为 2 时 bm 必须是短块或混合块的带图(reorderShortPart 读
// shortBands[0])。8 kHz 混合块的长块区有 72 条谱线,其中子带 2、3 的 36 条
// 不重排,直接由 12 点 IMDCT 读取,与 FFmpeg、mpg123 相同。
//
// reorder 是短块重排用的暂存,调用之间不保留内容,所以两个声道可以共用一个。
//
// 谱线全为零的子带不做变换。它的 IMDCT 为零,输出就是上一块留下的重叠部分。连重叠
// 部分也为零的子带,输出直接置零。
func (st *channelState) imdctBlock(spec *[576]float64, nz int, blockType int, nLongSubbands int, bm *bandMap, reorder, out *[576]float64) {
	work := spec
	aa := 31
	if blockType == 2 {
		clear(reorder[:])
		reorderShortPart(reorder, spec, bm)
		work = reorder
		aa = nLongSubbands - 1 // 含短块的 granule 只在长块子带之间做抗混叠,纯短块不做
		nz = 576               // 重排改变了谱线的位置,从头找
	}
	for nz > 0 && work[nz-1] == 0 {
		nz--
	}
	// 子带 0..end−1 可能有非零谱线。抗混叠只需做到最高的非零子带,它的上边界把能量带进
	// 上面一个子带,所以做了这个边界就要多变换一个子带
	end := (nz + 17) / 18
	aa = min(aa, end)
	if aa > 0 {
		antialias(work, aa)
		if aa == end && end < 32 {
			end++
		}
	}
	wt := blockType
	if blockType == 2 {
		wt = 0 // 混合块长部用正常窗
	}
	for sb := 0; sb < end; sb++ {
		in := (*[18]float64)(work[sb*18 : sb*18+18])
		ov, o := &st.overlap[sb], out[sb:]
		switch {
		case in[0] == 0 && allZero(in):
			flushOverlap(o, ov)
		case blockType == 2 && sb >= nLongSubbands:
			imdctShort(in, &imdctWin12[sb&1], o, ov)
		case sb < nLongSubbands:
			// 混合块的长部用正常窗,起始与结束块也如此
			imdct36(in, &imdctWin36[sb&1][0], o, ov)
		default:
			imdct36(in, &imdctWin36[sb&1][wt], o, ov)
		}
	}
	live := max(end, st.live)
	for sb := end; sb < live; sb++ {
		flushOverlap(out[sb:], &st.overlap[sb])
	}
	if live < 32 {
		for j := 0; j < 18; j++ {
			clear(out[j*32+live : j*32+32])
		}
	}
	st.live = end
}

// allZero 报告 x 是否全为零。各元素的位型相或后只看符号位以外的部分,所以负零也算零。
// 这比逐个做浮点比较的数组相等快。
func allZero(x *[18]float64) bool {
	var bits uint64
	for _, v := range x {
		bits |= math.Float64bits(v)
	}
	return bits<<1 == 0
}

// flushOverlap 处理谱线全为零的子带:输出是上一块留下的重叠部分,第 j 点写入 out[32j],
// 重叠部分随后清零。
func flushOverlap(out []float64, ov *[18]float64) {
	out = out[:17*32+1]
	for j, v := range ov {
		out[j*32] = v
	}
	*ov = [18]float64{}
}
