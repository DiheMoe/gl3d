package gl3d

import (
	"math"
	"math/rand"
	"slices"
	"testing"
)

func TestIMDCTWindows(t *testing.T) {
	// 正常块:sin(π/36 (i+½))
	if got := math.Abs(mdctWindows[0][0] - math.Sin(math.Pi/72)); got > 1e-12 {
		t.Fatalf("w0[0]=%g", mdctWindows[0][0])
	}
	if math.Abs(mdctWindows[0][17]-0.99904822) > 1e-6 {
		t.Fatalf("w0[17]=%g, want ~0.99904822", mdctWindows[0][17])
	}
	// 起始块:18..23 为 1,30..35 为 0,24..29 为 12 点正弦尾
	for i := 18; i <= 23; i++ {
		if mdctWindows[1][i] != 1 {
			t.Fatalf("w1[%d]=%g, want 1", i, mdctWindows[1][i])
		}
	}
	for i := 30; i <= 35; i++ {
		if mdctWindows[1][i] != 0 {
			t.Fatalf("w1[%d]=%g, want 0", i, mdctWindows[1][i])
		}
	}
	if got := math.Abs(mdctWindows[1][24] - math.Sin(math.Pi/12*6.5)); got > 1e-12 {
		t.Fatalf("w1[24]=%g", mdctWindows[1][24])
	}
	// 结束块是起始块的时间镜像
	for i := 0; i < 36; i++ {
		if mdctWindows[3][i] != mdctWindows[1][35-i] {
			t.Fatalf("w3[%d]=%g != w1[%d]=%g", i, mdctWindows[3][i], 35-i, mdctWindows[1][35-i])
		}
	}
	if math.Abs(shortWindow[0]-math.Sin(math.Pi/24)) > 1e-12 || math.Abs(shortWindow[11]-math.Sin(math.Pi/24*23)) > 1e-12 {
		t.Fatalf("shortWindow endpoints: %g %g", shortWindow[0], shortWindow[11])
	}
}

// refIMDCT 按 ISO 11172-3 §2.4.3.4.6 的定义式计算 n 点输出的 IMDCT:
// x_i = Σ_k X_k·cos(π/(2n)·(2i+1+n/2)(2k+1))。
func refIMDCT(in []float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		for k := range in {
			out[i] += in[k] * math.Cos(math.Pi/float64(2*n)*float64((2*i+1+n/2)*(2*k+1)))
		}
	}
	return out
}

// foldSign 返回频谱反相并入窗表后第 j 点的符号:奇数子带的奇数点取负。
func foldSign(parity, j int) float64 {
	if parity == 1 && j%2 == 1 {
		return -1
	}
	return 1
}

// 快速算法的 imdct36 逐点符合定义式:前 18 点加窗后与旧的重叠部分相加,后 18 点加窗后
// 成为新的重叠部分。三种长窗、两种子带奇偶都要对,因为窗、变换的末级系数与频谱反相的
// 符号合并在一张表里。输出只写间隔 32 的 18 个位置。
func TestIMDCT36MatchesDefinition(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	for parity := 0; parity < 2; parity++ {
		for _, wt := range []int{0, 1, 3} {
			for trial := 0; trial < 20; trial++ {
				var x, ov [18]float64
				for k := range x {
					x[k] = rng.Float64()*2 - 1
					ov[k] = rng.Float64()*2 - 1
				}
				var out [576]float64
				for i := range out {
					out[i] = 123
				}
				prev := ov
				sb := rng.Intn(32)
				imdct36(&x, &imdctWin36[parity][wt], out[sb:], &ov)
				y := refIMDCT(x[:], 36)
				for j := 0; j < 18; j++ {
					sign := foldSign(parity, j)
					if want := sign*y[j]*mdctWindows[wt][j] + prev[j]; math.Abs(out[sb+32*j]-want) > 1e-12 {
						t.Fatalf("parity %d window %d out[%d]=%.17g, want %.17g", parity, wt, j, out[sb+32*j], want)
					}
					if want := sign * y[18+j] * mdctWindows[wt][18+j]; math.Abs(ov[j]-want) > 1e-12 {
						t.Fatalf("parity %d window %d overlap[%d]=%.17g, want %.17g", parity, wt, j, ov[j], want)
					}
				}
				for i, v := range out {
					if (i < sb || (i-sb)%32 != 0) && v != 123 {
						t.Fatalf("out[%d] overwritten while transforming subband %d", i, sb)
					}
				}
			}
		}
	}
}

// imdctShort 的三个窗口各自符合定义式,加短窗后依次落在 36 点帧的第 6、12、18 点起。
func TestIMDCTShortMatchesDefinition(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	for parity := 0; parity < 2; parity++ {
		for trial := 0; trial < 20; trial++ {
			var x, ov [18]float64
			for k := range x {
				x[k] = rng.Float64()*2 - 1
				ov[k] = rng.Float64()*2 - 1
			}
			var out [576]float64
			prev := ov
			sb := rng.Intn(32)
			imdctShort(&x, &imdctWin12[parity], out[sb:], &ov)
			frame := refShortFrame(&x)
			for j := 0; j < 18; j++ {
				sign := foldSign(parity, j)
				if want := sign*frame[j] + prev[j]; math.Abs(out[sb+32*j]-want) > 1e-12 {
					t.Fatalf("parity %d out[%d]=%.17g, want %.17g", parity, j, out[sb+32*j], want)
				}
				if want := sign * frame[18+j]; math.Abs(ov[j]-want) > 1e-12 {
					t.Fatalf("parity %d overlap[%d]=%.17g, want %.17g", parity, j, ov[j], want)
				}
			}
		}
	}
}

// refShortFrame 按定义式算出一个短块子带的 36 点帧:三个窗口各做 12 点 IMDCT、加短窗,
// 依次从第 6、12、18 点起相加。x 是频主序三元组布局。
func refShortFrame(x *[18]float64) (frame [36]float64) {
	for w := 0; w < 3; w++ {
		var in [6]float64
		for m := range in {
			in[m] = x[w+3*m]
		}
		for i, v := range refIMDCT(in[:], 12) {
			frame[6+6*w+i] += v * shortWindow[i]
		}
	}
	return frame
}

// refHybrid 按 ISO 11172-3 的流程逐步计算一个声道的抗混叠、IMDCT、加窗、重叠相加与
// 频谱反相,作为 imdctBlock 的参照。它不跳过任何子带,也不合并任何一步。
type refHybrid struct{ overlap [32][18]float64 }

func (r *refHybrid) block(spec *[576]float64, blockType, nLong int, bm *bandMap) (out [576]float64) {
	work := *spec
	boundaries := 31
	if blockType == 2 {
		work = [576]float64{}
		reorderShortPart(&work, spec, bm)
		boundaries = nLong - 1
	}
	for b := 0; b < boundaries; b++ {
		for i := 0; i < 8; i++ {
			bu, bd := work[18*b+17-i], work[18*b+18+i]
			work[18*b+17-i] = bu*aliasCS[i] - bd*aliasCA[i]
			work[18*b+18+i] = bd*aliasCS[i] + bu*aliasCA[i]
		}
	}
	for sb := 0; sb < 32; sb++ {
		in := (*[18]float64)(work[sb*18 : sb*18+18])
		var frame [36]float64
		if blockType == 2 && sb >= nLong {
			frame = refShortFrame(in)
		} else {
			wt := blockType
			if blockType == 2 || sb < nLong {
				wt = 0
			}
			for i, v := range refIMDCT(in[:], 36) {
				frame[i] = v * mdctWindows[wt][i]
			}
		}
		for j := 0; j < 18; j++ {
			v := frame[j] + r.overlap[sb][j]
			r.overlap[sb][j] = frame[18+j]
			if sb%2 == 1 && j%2 == 1 {
				v = -v
			}
			out[j*32+sb] = v
		}
	}
	return out
}

// imdctBlock 在任意的块类型序列下与逐步计算的参照一致。用例覆盖四种块类型、混合块
// (含起始与结束块上的 mixed_block_flag)、各采样率的带图、谱线只占低频一段、中间整个
// 子带为零,以及 nz 给得比实际宽的情形。重叠状态跨 granule 延续,所以某一块高频为零、
// 下一块又有值的交替也在内。
func TestIMDCTBlockMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	var st channelState
	var reorder [576]float64 // 短块重排暂存
	var ref refHybrid
	var out [576]float64
	for i := range out {
		out[i] = 123 // 每一块都必须写满
	}
	for gr := 0; gr < 600; gr++ {
		blockType, nLong := rng.Intn(4), 0
		if blockType != 0 && rng.Intn(2) == 0 {
			nLong = 2
		}
		var bm *bandMap
		if blockType == 2 {
			shape := shapeShort
			if nLong == 2 {
				shape = shapeMixed
			}
			bm = bandMapFor(mpegVersion(rng.Intn(3)), rng.Intn(3), shape)
		}
		// 实际的非零上界
		top := []int{0, 1, 17, 18, 19, 36, 100, 300, 540, 558, 559, 576, rng.Intn(577), rng.Intn(577)}[rng.Intn(14)]
		var spec [576]float64
		for i := 0; i < top; i++ {
			spec[i] = rng.Float64()*2 - 1
		}
		for k := rng.Intn(3); k > 0; k-- {
			sb := rng.Intn(32)
			clear(spec[sb*18 : sb*18+18])
		}
		nz := top
		if rng.Intn(3) == 0 {
			nz = top + rng.Intn(577-top)
		}
		want := ref.block(&spec, blockType, nLong, bm)
		st.imdctBlock(&spec, nz, blockType, nLong, bm, &reorder, &out)
		for i := range out {
			if math.Abs(out[i]-want[i]) > 1e-12 {
				t.Fatalf("granule %d (block type %d, long subbands %d, %d lines): slot %d subband %d = %.17g, want %.17g",
					gr, blockType, nLong, top, i/32, i%32, out[i], want[i])
			}
		}
	}
}

func TestOverlapAddLongBlocks(t *testing.T) {
	// 两个连续长块:第一块尾部进入 overlap,第二块输出含重叠和
	var st channelState
	var reorder [576]float64 // 短块重排暂存
	var spec [576]float64
	for i := range spec {
		spec[i] = 0.01
	}
	var out1, out2 [576]float64
	s1, s2 := spec, spec // imdctBlock 就地抗混叠,每次传入同一输入的副本
	st.imdctBlock(&s1, 576, 0, 0, nil, &reorder, &out1)
	st.imdctBlock(&s2, 576, 0, 0, nil, &reorder, &out2)
	// 同一输入的第二块输出应不同于第一块(重叠相加生效),且都不为零
	nonzero1, nonzero2 := 0.0, 0.0
	for i := range out1 {
		nonzero1 += math.Abs(out1[i])
		nonzero2 += math.Abs(out2[i])
	}
	if nonzero1 == 0 || nonzero2 == 0 {
		t.Fatalf("outputs zero: %g %g", nonzero1, nonzero2)
	}
	if nonzero1 == nonzero2 {
		t.Fatal("overlap-add has no effect")
	}
}

func TestShortBlockLayout(t *testing.T) {
	// 短块:窗口 0 的冲激应在 6..17 出现正弦形输出,0..5 与 30..35 为 0
	var st channelState
	var reorder [576]float64 // 短块重排暂存
	var spec [576]float64
	// MPEG-1 44100 短块 sfb 带 0 宽度 4/窗,子带 0 覆盖窗口频率 0..5
	// 在带交错布局中,带 0 窗口 0 的 4 个值位于 spec[0..3]
	spec[0] = 1
	var out [576]float64
	st.imdctBlock(&spec, 576, 2, 0, bandMapFor(mpeg1, 0, shapeShort), &reorder, &out)
	// 子带 0、窗口 0:12 点 IMDCT 在 x=[1,0,0,0,0,0] 时为 cos(π/24(2i+7)),加短窗,
	// 落在帧偏移 6..17。子带 0 的第 j 个时隙在 out[32j]
	for i := 0; i < 6; i++ {
		if out[32*i] != 0 {
			t.Fatalf("frame[%d]=%g, want 0 before first window", i, out[32*i])
		}
	}
	for i := 0; i < 12; i++ {
		want := math.Cos(math.Pi/24*float64(2*i+7)) * shortWindow[i]
		if math.Abs(out[32*(6+i)]-want) > 1e-12 {
			t.Fatalf("frame[%d]=%g, want %g", 6+i, out[32*(6+i)], want)
		}
	}
}

func TestAntialiasButterfly(t *testing.T) {
	var spec [576]float64
	spec[17] = 0.5  // 子带 0 顶部
	spec[18] = -0.3 // 子带 1 底部
	antialias(&spec, 1)
	c, s := aliasCA[0], aliasCS[0]
	u, d := -0.3, 0.5
	// 下端(lower)= u·cs + d·ca,上端(upper)= d·cs − u·ca(dist10 III_antialias)
	if math.Abs(spec[18]-(u*s+d*c)) > 1e-12 {
		t.Fatalf("spec[18]=%g, want %g", spec[18], u*s+d*c)
	}
	if math.Abs(spec[17]-(d*s-u*c)) > 1e-12 {
		t.Fatalf("spec[17]=%g, want %g", spec[17], d*s-u*c)
	}
}

// 8 kHz 混合块的短块区从第 72 条谱线开始。
// 短块区之下原样复制,短块区按带重排为频主序三元组。
func TestReorderShortPartMixed8k(t *testing.T) {
	bm := bandMapFor(mpeg25, 2, shapeMixed)
	var src, dst [576]float64
	for i := range src {
		src[i] = float64(i + 1)
	}
	reorderShortPart(&dst, &src, bm)
	if !slices.Equal(dst[:72], src[:72]) {
		t.Fatal("lines below the short part moved")
	}
	for _, b := range bm.shortBands {
		for f := 0; f < b.width; f++ {
			for w := 0; w < 3; w++ {
				if got, want := dst[72+3*(b.freqBase+f)+w], src[b.posA+w*b.width+f]; got != want {
					t.Fatalf("band at %d window %d line %d: got %v, want %v", b.posA, w, f, got, want)
				}
			}
		}
	}
}

func TestAllZero(t *testing.T) {
	var x [18]float64
	if !allZero(&x) {
		t.Fatal("zero array reported non-zero")
	}
	x[7] = math.Copysign(0, -1)
	if !allZero(&x) {
		t.Fatal("negative zero reported non-zero")
	}
	for i := range x {
		for _, v := range []float64{1, -1, math.SmallestNonzeroFloat64, math.NaN(), math.Inf(1)} {
			var y [18]float64
			y[i] = v
			if allZero(&y) {
				t.Fatalf("%v at %d reported zero", v, i)
			}
		}
	}
}
