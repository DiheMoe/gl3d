package gl3d

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
)

// segment 返回语料文件的前 n 个音频帧,不含开头的标签与标签帧。第一个音频帧不回指
// 更早的 main data,所以这一段可以接在任何流的后面。
func segment(t *testing.T, name string, n int) []byte {
	t.Helper()
	data := readCorpus(t, name)
	starts, _ := audioFrames(t, data)
	if len(starts) <= n {
		t.Fatalf("%s has %d audio frames, want more than %d", name, len(starts), n)
	}
	return data[starts[0]:starts[n]]
}

// part 是 followAll 交付的一段:格式不变的一串采样。
type part struct {
	rate, ch int
	pcm      []float64
}

// followAll 以 FollowFormat 解码到流结束,按格式变化把输出分段。每次 ErrFormatChanged
// 之后格式必须确实变了。
func followAll(t *testing.T, data []byte, opts ...Option) (*Decoder, []part, error) {
	t.Helper()
	ctx := context.Background()
	d, err := NewDecoder(ctx, bytes.NewReader(data), append(opts, FollowFormat())...)
	if err != nil {
		return nil, nil, err
	}
	parts := []part{{rate: d.SampleRate(), ch: d.Channels()}}
	buf := make([]float64, 4096)
	for {
		n, err := d.ReadPCM(ctx, buf)
		cur := &parts[len(parts)-1]
		cur.pcm = append(cur.pcm, buf[:n*d.Channels()]...)
		switch {
		case err == io.EOF:
			return d, parts, nil
		case errors.Is(err, ErrFormatChanged):
			if n != 0 {
				t.Fatalf("ErrFormatChanged came with %d sample frames", n)
			}
			if d.SampleRate() == cur.rate && d.Channels() == cur.ch {
				t.Fatal("ErrFormatChanged without a change of sample rate or channel count")
			}
			parts = append(parts, part{rate: d.SampleRate(), ch: d.Channels()})
		case err != nil:
			return d, parts, err
		case n == 0:
			t.Fatal("no progress: (0, nil)")
		}
	}
}

// alone 以严格模式单独解码一段,作为期望值。
func alone(t *testing.T, seg []byte) []float64 {
	t.Helper()
	_, pcm, err := decodeMode(t, bytes.NewReader(seg), Strict())
	if err != nil {
		t.Fatal(err)
	}
	return pcm
}

// 版本或采样率变化处是另一条流的开头,解码状态全部复位,所以每一段的输出都与单独解码
// 这一段逐位相同。两种模式结果一样,报告是干净的。
func TestFollowFormatAcrossSampleRates(t *testing.T) {
	segs := [][]byte{
		segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 30),
		segment(t, "sine330-stereo-22k05-cbr64.mp3", 30),
		segment(t, "pluck-stereo-48k-cbr128-lame.mp3", 30),
		segment(t, "pluck-stereo-8k-cbr16-lame.mp3", 12),
	}
	want := []part{{44100, 1, alone(t, segs[0])}, {22050, 2, alone(t, segs[1])}, {48000, 2, alone(t, segs[2])}, {8000, 2, alone(t, segs[3])}}
	for _, m := range bothModes {
		d, parts, err := followAll(t, bytes.Join(segs, nil), m.opts...)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		if len(parts) != len(want) {
			t.Fatalf("%s: %d parts, want %d", m.name, len(parts), len(want))
		}
		for i, p := range parts {
			if p.rate != want[i].rate || p.ch != want[i].ch || !slices.Equal(p.pcm, want[i].pcm) {
				t.Fatalf("%s: part %d is %d Hz %d ch with %d values, want %d Hz %d ch with %d values and the same samples",
					m.name, i, p.rate, p.ch, len(p.pcm), want[i].rate, want[i].ch, len(want[i].pcm))
			}
		}
		if r := d.Report(); !r.Clean() || r.AudioFrames != 102 {
			t.Fatalf("%s: report %+v, want clean with 102 frames", m.name, r)
		}
	}
}

// 只变声道数时解码状态不复位,第 0 声道的重叠部分与合成滤波器状态接着用。前一段是立体声
// 帧,第 0 声道的谱数据与单声道流的对应帧相同,第 1 声道为零,也不用 MS 与 intensity。
// 所以前一段的第 0 声道接上后一段,与整条单声道流的解码逐位相同。复位的话,变化之后的
// 第一帧缺了前一帧的重叠部分,输出就不同。
func TestFollowFormatKeepsStateAcrossChannelCounts(t *testing.T) {
	frames := make([][2][2]l3Gran, 12)
	for f := range frames {
		for gr := range 2 {
			frames[f][gr][0] = l3Gran{lines: pattern(200, 1+(2*f+gr)%6)}
		}
	}
	const at = 6
	want := alone(t, buildL3Stream(t, 3, 0, frames))
	data := cat(buildL3Stream(t, 0, 0, frames[:at]), buildL3Stream(t, 3, 0, frames[at:]))
	for _, m := range bothModes {
		_, parts, err := followAll(t, data, m.opts...)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		if len(parts) != 2 || parts[0].ch != 2 || parts[1].ch != 1 {
			t.Fatalf("%s: %d parts, want stereo then mono", m.name, len(parts))
		}
		var got []float64
		for i := 0; i < len(parts[0].pcm); i += 2 {
			got = append(got, parts[0].pcm[i])
		}
		got = append(got, parts[1].pcm...)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: channel 0 across the change differs from the mono stream", m.name)
		}
	}
}

// 单独一个格式不同的帧得不到下一帧的确认,更可能是帧头损坏,仍按不跟随时处理:严格
// 模式报不支持,宽松模式跳过。没有 ErrFormatChanged。
func TestFollowFormatNeedsConfirmation(t *testing.T) {
	mono := segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 30)
	one := segment(t, "sine440-stereo-44k1-cbr192-shine.mp3", 1)
	data := cat(mono, one, mono)
	var u *UnsupportedError
	if _, _, err := followAll(t, data, Strict()); !errors.As(err, &u) || u.Feature != "mid-stream format change" {
		t.Fatalf("strict: err=%v, want UnsupportedError for the format change", err)
	}
	d, parts, err := followAll(t, data, lenient())
	if err != nil {
		t.Fatal(err)
	}
	if r := d.Report(); len(parts) != 1 || r.AudioFrames != 60 || r.First == nil || r.First.Kind != IssueUnsupported {
		t.Fatalf("lenient: %d parts, report %+v, want one part of 60 frames and an unsupported issue", len(parts), r)
	}
}

// 格式变化的帧之后源就出错时,无从确认这次变化。这时报告的是源的错误,而不是把它当成
// 得不到确认的格式变化。
func TestFollowFormatSourceErrorAfterChange(t *testing.T) {
	mono := segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 10)
	stereo := segment(t, "sine440-stereo-44k1-cbr192-shine.mp3", 1)
	boom := errors.New("boom")
	for _, m := range bothModes {
		r := &dataWithErrReader{r: bytes.NewReader(cat(mono, stereo)), err: boom}
		d, err := NewDecoder(context.Background(), r, append(m.opts, FollowFormat())...)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]float64, 8192)
		for err == nil {
			_, err = d.ReadPCM(context.Background(), buf)
		}
		if err != boom {
			t.Fatalf("%s: err=%v, want the source error", m.name, err)
		}
	}
}
