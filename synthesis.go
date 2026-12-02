package gl3d

import "math"

// 多相合成滤波器组。ISO 11172-3 的定义是:每列 32 个子带采样 S 经矩阵乘得 64 点的
// V[i] = Σ_k cos((16+i)(2k+1)π/64)·S[k],最近 16 列的 V 拼成 512 点的 U,乘合成窗 D
// (synthesis_window.go 中的协议常数),32 个 PCM 各是 16 个间隔 32 的乘积之和。
// 这里按下面两点重排计算,结果与定义式只差浮点舍入。
//
// 记 X 为 S 的 32 点 DCT-II。V 可由 X 按对称关系展开,U 从列龄 a(0 为最新)为偶数的列
// 取 V[0..31],从列龄为奇数的列取 V[32..63]:
//
//	a 为偶数:V[i] = X[16+i](i < 16),V[16] = 0,V[32−i] = −X[16+i]
//	a 为奇数:V[32+i] = −X[16−i](0 ≤ i ≤ 16),V[64−i] = −X[16−i](1 ≤ i ≤ 16)
//
// 所以只存每列的 X。窗满足 D[512−n] = −D[n](n 不是 64 的倍数),输出 32−i 在列龄 a
// 上的系数等于输出 i 在列龄 15−a 上的系数取负。于是对 1 ≤ i ≤ 15,
//
//	pcm[i]    = Σ_{a 偶} X_a[16+i]·D[32a+i]       − Σ_{a 奇} X_a[16−i]·D[32a+i]
//	pcm[32−i] = Σ_{a 偶} X_a[16+i]·D[32(15−a)+i] + Σ_{a 奇} X_a[16−i]·D[32(15−a)+i]
//
// 两个输出读同一组 X 与同一组系数。pcm[0] 是第一式取 i = 0,pcm[16] 只有奇数列龄的
// −X_a[0]·D[32a+16]。

// Lee 分解各级系数 1/(2·cos((2i+1)π/(2n))),i < n/2。init 按公式生成。
var (
	dctC32 [16]float64
	dctC16 [8]float64
	dctC8  [4]float64
	dctC4  [2]float64
	dctC2  float64
)

func init() {
	coef := func(c []float64) {
		n := 2 * len(c)
		for i := range c {
			c[i] = 1 / (2 * math.Cos(float64(2*i+1)*math.Pi/float64(2*n)))
		}
	}
	coef(dctC32[:])
	coef(dctC16[:])
	coef(dctC8[:])
	coef(dctC4[:])
	dctC2 = 1 / (2 * math.Cos(math.Pi/4))
}

// synthWin[i][a] = D[32a+i],是输出 i 与 32−i 共用的 16 个窗系数,0 ≤ i ≤ 16。
var synthWin [17][16]float64

func init() {
	for i := range synthWin {
		for a := range synthWin[i] {
			synthWin[i][a] = synthWindowD[32*a+i]
		}
	}
}

// synthState 是单声道的合成滤波器组状态。x 是 16 列的环,每列存一列子带采样的
// 32 点 DCT-II,col 是最新一列的列号。环存两份(x[i] 与 x[i+512] 恒等),从最新一列
// 起连续读 16 列无需回绕。
type synthState struct {
	x   [1024]float64
	col int
}

// synthColumn 把一列 32 个子带采样变为 32 个 PCM 样本,写入 pcm 中间隔 stride 的位置。
// 加窗时把列龄 a(偶数)与 15−a 配成一对:两列各读一个 X,配上系数 D[32a+i] 与
// D[32(15−a)+i],四次乘法同时累加进 pcm[i] 与 pcm[32−i]。一对里的中间量不多于寄存器
// 数,所以这样分组而不是先把 16 个系数都读出来。
func (st *synthState) synthColumn(s *[32]float64, pcm []float64, stride int) {
	pcm = pcm[:31*stride+1]
	st.col = (st.col + 15) & 15
	dct32(s, (*[32]float64)(st.x[st.col*32:st.col*32+32]), (*[32]float64)(st.x[st.col*32+512:st.col*32+544]))
	// w[32a+j] 是列龄 a 的 X[j]
	w := (*[512]float64)(st.x[st.col*32 : st.col*32+512])
	k := &synthWin[0]
	even := w[16]*k[0] + w[80]*k[2] + w[144]*k[4] + w[208]*k[6] +
		w[272]*k[8] + w[336]*k[10] + w[400]*k[12] + w[464]*k[14]
	odd := w[48]*k[1] + w[112]*k[3] + w[176]*k[5] + w[240]*k[7] +
		w[304]*k[9] + w[368]*k[11] + w[432]*k[13] + w[496]*k[15]
	pcm[0] = even - odd
	k = &synthWin[16]
	pcm[16*stride] = -(w[32]*k[1] + w[96]*k[3] + w[160]*k[5] + w[224]*k[7] +
		w[288]*k[9] + w[352]*k[11] + w[416]*k[13] + w[480]*k[15])
	for i := 1; i < 16; i++ {
		k := &synthWin[i]
		e, o, ke, ko := w[16+i], w[496-i], k[0], k[15]
		a0 := e*ke - o*ko
		b0 := e*ko + o*ke
		e, o, ke, ko = w[80+i], w[432-i], k[2], k[13]
		a1 := e*ke - o*ko
		b1 := e*ko + o*ke
		e, o, ke, ko = w[144+i], w[368-i], k[4], k[11]
		a0 += e*ke - o*ko
		b0 += e*ko + o*ke
		e, o, ke, ko = w[208+i], w[304-i], k[6], k[9]
		a1 += e*ke - o*ko
		b1 += e*ko + o*ke
		e, o, ke, ko = w[272+i], w[240-i], k[8], k[7]
		a0 += e*ke - o*ko
		b0 += e*ko + o*ke
		e, o, ke, ko = w[336+i], w[176-i], k[10], k[5]
		a1 += e*ke - o*ko
		b1 += e*ko + o*ke
		e, o, ke, ko = w[400+i], w[112-i], k[12], k[3]
		a0 += e*ke - o*ko
		b0 += e*ko + o*ke
		e, o, ke, ko = w[464+i], w[48-i], k[14], k[1]
		a1 += e*ke - o*ko
		b1 += e*ko + o*ke
		pcm[i*stride] = a0 + a1
		pcm[(32-i)*stride] = b0 + b1
	}
}

// synthGranule 把 imdctBlock 输出的 18 列子带采样合成为 576 个 PCM 样本,第 n 个写入
// pcm[n*stride](交错输出时 stride 为声道数)。
func synthGranule(st *synthState, td *[576]float64, pcm []float64, stride int) {
	pcm = pcm[:575*stride+1]
	for j := 0; j < 18; j++ {
		st.synthColumn((*[32]float64)(td[j*32:j*32+32]), pcm[j*32*stride:], stride)
	}
}
