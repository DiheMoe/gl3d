package gl3d

import (
	"math"
	"math/rand"
	"testing"
)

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

// 抗混叠蝶形的系数由 ISO 11172-3 Table B.9 的 ci 算出,cs = 1/√(1+ci²),ca = ci·cs。
// 这里另抄一份 ci,核对解码器里的那份。最小的几个系数抄错末位时,输出的误差远低于与
// 参考解码器对比的门槛,只有这样逐个核对才能发现。
func TestAliasCoefficientsMatchISO(t *testing.T) {
	ci := [8]float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037}
	for i, c := range ci {
		cs := 1 / math.Sqrt(1+c*c)
		if math.Abs(aliasCS[i]-cs) > 1e-15 || math.Abs(aliasCA[i]-c*cs) > 1e-15 {
			t.Errorf("coefficient %d: cs=%.17g ca=%.17g, want %.17g and %.17g from ci=%g", i, aliasCS[i], aliasCA[i], cs, c*cs, c)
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
