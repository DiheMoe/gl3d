package gl3d

import (
	"context"
	"errors"
	"math"
)

// 定位。位置都以采样帧计。分帧层给每个音频帧一个流里的采样序号,每个帧都按满帧计,
// 这个序号与顺序解码的解码序号在完好的流上相同。流里有帧被丢弃时,顺序解码的序号
// 不含这些帧,两者就不同了,这时定位到的位置是近似的。

// indexPoint 记下一个音频帧交出之前分帧层的状态,定位时从这里重新开始分帧。
type indexPoint struct {
	sample   int64   // 这一帧的第一个采样在流里的序号
	off      int64   // 这一帧在流中的字节偏移
	frames   int64   // f.frames
	tagBytes int64   // f.tagBytes
	header   [4]byte // f.headerBytes,也就是流的格式
}

// maxIndexPoints 是索引点数的上限。记满后去掉一半、间隔加倍,所以索引固定占 7.5 KB。
// 定位时从不晚于目标的最近一个点开始分帧,多分帧的不超过一个间隔。只分帧不解码时每帧
// 约 0.1 µs。1 小时的流间隔至多 1024 帧,128 kbps 下多读约 0.4 MB、多花约 0.1 ms。
// 取 192 而不是 256,是为了让 Decoder 不超过 56 KB。超过 32 KB 的对象按 8 KB 的页分配,
// 256 个点会让它多占一页。
const maxIndexPoints = 192

// minIndexSpacing 是索引点最初的间隔,以采样计。它是 LSF 一帧的采样数,所以开始时每帧
// 都记。
const minIndexSpacing = 576

// recordIndex 在交出 buf 起点处的帧之前记下它的索引点。源没有实现 io.Seeker 时用不上
// 索引,不记。一个点与它在有序位置上的前后两个点都至少相隔 indexSpacing 个采样才插入,
// 所以定位回来重新读到的帧不会重复记,以前没有记过的区段会补上。间隔按采样而不按帧数
// 量,因为解码器丢弃的帧会让 f.frames 回退,同一个位置先后两遍的帧数可能不同。
func (f *framer) recordIndex() {
	if !f.s.maySeek() {
		return
	}
	p := indexPoint{sample: f.samples, off: f.s.tell(), frames: f.frames, tagBytes: f.tagBytes, header: f.headerBytes}
	i, ok := f.indexSlot(p.sample)
	if !ok {
		return
	}
	if f.nIndex == maxIndexPoints {
		// 去掉一半,第一个点(流的开头)留下
		for k := 0; k < maxIndexPoints/2; k++ {
			f.index[k] = f.index[2*k]
		}
		f.nIndex = maxIndexPoints / 2
		f.indexSpacing *= 2
		if i, ok = f.indexSlot(p.sample); !ok {
			return
		}
	}
	copy(f.index[i+1:f.nIndex+1], f.index[i:f.nIndex])
	f.index[i] = p
	f.nIndex++
}

// indexSlot 返回采样序号 sample 在有序索引里的插入位置。它离前一个点或后一个点不到
// indexSpacing 个采样时 ok 为假。
func (f *framer) indexSlot(sample int64) (int, bool) {
	at := f.indexBefore(sample) + 1
	if at > 0 && sample-f.index[at-1].sample < f.indexSpacing {
		return at, false
	}
	if at < f.nIndex && f.index[at].sample-sample < f.indexSpacing {
		return at, false
	}
	return at, true
}

// indexBefore 返回不晚于采样序号 t 的最后一个索引点的下标,没有时返回 -1。
func (f *framer) indexBefore(t int64) int {
	at := -1
	for lo, hi := 0, f.nIndex; lo < hi; {
		if mid := (lo + hi) / 2; f.index[mid].sample <= t {
			at, lo = mid, mid+1
		} else {
			hi = mid
		}
	}
	return at
}

// unread 撤回刚交出、还没有解码的帧 af,下一次 next 重新交出它。
func (f *framer) unread(af audioFrame) {
	f.pending = 0
	f.frames--
	f.samples -= int64(af.header.samplesPerFrame)
	f.gap = f.gap || af.gap
	f.unconfirmed = af.unconfirmed
}

// framerMark 是分帧层在两帧之间的状态,用来在扫描之后回到原处。
type framerMark struct {
	off                       int64
	frames, samples, tagBytes int64
	header                    frameHeader
	headerBytes               [4]byte
	gap, unconfirmed          bool
	rep                       Report
}

// mark 记下当前状态。上一次交出的帧必须已经解码或撤回。
func (f *framer) mark() framerMark {
	return framerMark{
		off: f.s.tell() + int64(f.pending), frames: f.frames, samples: f.samples, tagBytes: f.tagBytes,
		header: f.header, headerBytes: f.headerBytes, gap: f.gap, unconfirmed: f.unconfirmed, rep: f.rep,
	}
}

// reset 回到 m 记下的状态。源不能回退而位置已经越过 m 时返回 ErrNotSeekable。
func (f *framer) reset(m framerMark) error {
	if err := f.s.seekTo(m.off); err != nil {
		return err
	}
	f.pending = 0
	f.frames, f.samples, f.tagBytes = m.frames, m.samples, m.tagBytes
	f.header, f.headerBytes, f.gap, f.unconfirmed, f.rep = m.header, m.headerBytes, m.gap, m.unconfirmed, m.rep
	return nil
}

// seekSample 让分帧层交出包含流里第 t 个采样的音频帧,途中的帧只分帧不解码。t 在流的
// 结尾之后时返回 errEndOfAudio,这时 f.samples 是流的总采样数。t 在当前位置之前而源
// 不能回退时返回 ErrNotSeekable,状态不变。
func (f *framer) seekSample(ctx context.Context, t int64) (audioFrame, error) {
	at := f.indexBefore(t)
	switch {
	case at >= 0 && (t < f.samples || f.index[at].sample > f.samples):
		// 往回必须从索引点开始。往前时索引点比当前位置更靠近 t 才用它,省去中间的读取
		p := f.index[at]
		if err := f.s.seekTo(p.off); err != nil {
			return audioFrame{}, err
		}
		f.pending = 0
		f.frames, f.samples, f.tagBytes = p.frames, p.sample, p.tagBytes
		// 索引点的帧头当初解析成功过,流的 free format 帧长也没有变
		f.header, _ = f.parseHeader(p.header)
		f.headerBytes = p.header
		f.gap, f.unconfirmed = true, false
	case t < f.samples:
		return audioFrame{}, ErrNotSeekable
	}
	for {
		af, err := f.next(ctx)
		if err != nil {
			return audioFrame{}, err
		}
		if f.samples > t {
			return af, nil
		}
	}
}

// preroll 返回定位时要提前多少个采样开始解码,解码器的状态才与顺序解码到那里时完全
// 相同。目标帧的输出取决于此前两帧的频谱(IMDCT 的重叠部分与合成滤波器的历史),这两帧
// 又要有完整的 bit reservoir,也就是它们之前的帧带的 main data 凑够 reservoir 的上限。
// 每帧的 main data 按这种格式最小的帧长算。
//
// 跟随格式变化时不知道目标处的格式,取各种格式里最大的那个值。表内码率是 24 kHz 立体声
// 8 kbps 的 257 帧。free format 的帧长固定而版本与声道数可以变,按 side information 与
// reservoir 都最大的 MPEG-1 立体声算。
func (d *Decoder) preroll() int64 {
	h := d.header
	if d.fr.follow {
		if !h.free {
			return 257 * 576
		}
		main := max(d.fr.freeBase-4-2-32, 1)
		return int64((511+main-1)/main+2) * 1152
	}
	least := d.fr.freeBase
	if !h.free {
		least = 72 * 8000 / h.sampleRate
		if !h.version.lsf() {
			least = 144 * 32000 / h.sampleRate
		}
	}
	main := max(least-4-2-h.sideInfoSize, 1)
	frames := (reservoirSize(h.version)+main-1)/main + 2
	return int64(frames) * int64(h.samplesPerFrame)
}

// tailCut 返回尾裁区间,以流里的采样序号计。没有尾裁时区间为空。
func (d *Decoder) tailCut() (from, to int64) {
	return max(d.tailFrom, d.headTrim), max(d.tailTo, d.headTrim)
}

// streamIndex 把交付序号换算成流里的采样序号,也就是补上头裁与尾裁去掉的采样。
func (d *Decoder) streamIndex(p int64) int64 {
	// p 可以大到加上裁掉的采样就溢出。那样的位置反正在流的结尾之后,取最大值
	q := p + d.headTrim
	if from, to := d.tailCut(); q >= from {
		q += to - from
	}
	if q < p {
		return math.MaxInt64
	}
	return q
}

// deliveredIndex 把流里的采样序号换算成交付序号,是 streamIndex 的逆。
func (d *Decoder) deliveredIndex(q int64) int64 {
	from, to := d.tailCut()
	return q - min(q, d.headTrim) - min(max(q-from, 0), to-from)
}

// Position 返回下一个要交付的采样帧的序号。序号从 0 起,不含 gapless 裁剪掉的采样帧。
func (d *Decoder) Position() int64 { return d.position }

// Seek 把解码位置移到第 p 个采样帧,下一次 ReadPCM 从它开始交付。p 的含义与 Position
// 相同。p 超过流的结尾时,下一次 ReadPCM 返回 io.EOF。
//
// 流完好时,定位之后的输出与从头顺序解码到同一位置的输出逐位相同。为此解码器从目标
// 之前足够远的地方开始解码,丢掉目标之前的采样。宽松模式下流里有帧被丢弃或跳过时,
// 位置按每个音频帧都满帧来算,与顺序解码的位置可能差出被丢弃的帧。
//
// 往前定位对任何输入都可以。往回定位要求输入能回退,也就是实现了 io.Seeker 而且它的
// Seek 可用,否则返回 ErrNotSeekable,位置不变。找目标途中的读取错误、取消以及严格模式
// 下途中发现的异常原样返回。这时输入能回退则位置不变,还可以接着解码,不能回退则解码
// 以这个错误结束。解码已经以错误结束时返回那个错误。
//
// 传了 FollowFormat 时,定位之后 SampleRate 与 Channels 给出目标处的格式,不另外返回
// ErrFormatChanged。为此目标之前要解码的那些帧在 Seek 里就解码,其中的错误与取消同
// ReadPCM 里的一样结束解码,宽松模式下也可能是 ErrNoAudio。只有声道数变化的那一处
// 附近,定位之后的输出与顺序解码有舍入以外的差别,因为顺序解码时各声道的滤波器状态是
// 延续过来的。
//
// 定位途中经过的数据不计入 Report。定位过之后,流结束时不再核对声明的帧数。
func (d *Decoder) Seek(ctx context.Context, p int64) error {
	if p < 0 {
		return errors.New("gl3d: negative seek position")
	}
	if d.termErr != nil {
		return d.termErr
	}
	if p == d.position {
		return nil
	}
	nch := d.Channels()
	if queued := int64((len(d.pcm) - d.pcmOff) / nch); p > d.position && p-d.position < queued {
		// 目标还在已经解码的采样里。正好在它们之后的位置不走这里,因为下一帧的格式可能
		// 不同,要由下面的 settleFormat 处理
		d.pcmOff += int(p-d.position) * nch
		d.position = p
		return nil
	}
	q := d.streamIndex(p)
	t := max(q-d.preroll(), 0)
	if p > d.position && !d.finished && t <= d.fr.samples {
		// 目标就在前面不远。接着解码,丢掉目标之前的采样,解码状态一直是连续的
		d.pcm, d.pcmOff = d.pcm[:0], 0
		d.floor, d.position = q, p
		return d.settleFormat(ctx, q)
	}
	if d.finished && p > d.position {
		// 已经在流的结尾
		d.position = p
		return nil
	}
	return d.reposition(ctx, p, q, t)
}

// reposition 让分帧层从流里第 t 个采样所在的帧重新开始,复位解码状态,并把交付的起点
// 定在流里的第 q 个采样,也就是交付序号 p。
func (d *Decoder) reposition(ctx context.Context, p, q, t int64) error {
	if d.hasHeld {
		d.fr.unread(d.held)
		d.hasHeld = false
	}
	m := d.fr.mark()
	af, err := d.fr.seekSample(ctx, t)
	if err != nil && err != errEndOfAudio {
		// 回不到原处就无法接着解码
		if rerr := d.fr.reset(m); rerr != nil && err != ErrNotSeekable {
			d.termErr, d.finished = err, true
		}
		return err
	}
	d.fr.rep = m.rep
	d.pcm, d.pcmOff = d.pcm[:0], 0
	d.position, d.seeked = p, true
	if err == errEndOfAudio {
		d.total = d.fr.samples
		d.finished = true
		return nil
	}
	if af.header.version != d.header.version {
		d.rsv = newReservoir(reservoirSize(af.header.version))
	}
	d.rsv.reset()
	d.chState = [2]channelState{}
	d.synthSt = [2]synthState{}
	d.header = af.header
	af.changed = false
	d.held, d.hasHeld = af, true
	d.finished = false
	d.pcmTotal = d.fr.samples - int64(af.header.samplesPerFrame)
	d.dropped = 0
	d.framesDecoded = d.fr.frames - 1
	d.floor = q
	return d.settleFormat(ctx, q)
}

// settleFormat 在跟随格式变化时把目标之前的帧当场解完,包括含有流里第 q 个采样的那
// 一帧。途中的格式变化不告诉调用方,返回时 SampleRate 与 Channels 就是目标处的格式。
// 不跟随格式变化时格式不变,这些帧留给 ReadPCM 去解码。解码出错时解码以这个错误结束。
func (d *Decoder) settleFormat(ctx context.Context, q int64) error {
	if !d.fr.follow {
		return nil
	}
	for !d.finished && d.pcmTotal <= q {
		if err := d.decodeFrame(ctx); err != nil && err != ErrFormatChanged {
			d.termErr, d.finished = err, true
			d.note(err)
			return err
		}
	}
	return nil
}

// Length 返回流的总采样帧数,不含 gapless 裁剪掉的采样帧。流完好时,它等于顺序解码到
// 结尾时 Frames 的值。流用 Xing/Info 或 VBRI 声明了帧数时按声明算出,不做任何读取,
// 实际的帧数与声明不符时仍以声明为准。没有声明时,输入能回退就分帧到流的结尾数出来,
// 再回到原处,结果记下来不再重算。输入不能回退时返回 -1,解码到结尾之后才知道。分帧
// 途中的读取错误、取消以及严格模式下途中发现的异常原样返回,解码位置不变。
func (d *Decoder) Length(ctx context.Context) (int64, error) {
	if n := d.declaredFrames(); n >= 0 {
		return d.deliveredIndex(n * int64(d.firstSamplesPerFrame)), nil
	}
	if d.total >= 0 {
		return d.deliveredIndex(d.total), nil
	}
	if d.termErr != nil {
		return -1, d.termErr
	}
	if !d.fr.s.seekable() {
		return -1, nil
	}
	if d.hasHeld {
		d.fr.unread(d.held)
		d.hasHeld = false
	}
	m := d.fr.mark()
	_, err := d.fr.seekSample(ctx, math.MaxInt64)
	total := d.fr.samples
	if rerr := d.fr.reset(m); rerr != nil {
		d.termErr, d.finished = rerr, true
		return -1, rerr
	}
	if err != errEndOfAudio {
		return -1, err
	}
	d.total = total
	return d.deliveredIndex(total), nil
}
