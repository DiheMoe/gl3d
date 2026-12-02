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

// 只有声道数变化时,各声道的滤波器状态延续。此前没用过的右声道从零状态开始,输出与
// 单独解码逐位相同。左声道带着上一段的重叠与滤波器历史,它们影响不到两帧以后,所以
// 从第三帧起也与单独解码逐位相同。
func TestFollowFormatAcrossChannelCounts(t *testing.T) {
	mono := segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 30)
	stereo := segment(t, "sine440-stereo-44k1-cbr192-shine.mp3", 30)
	wantMono, wantStereo := alone(t, mono), alone(t, stereo)
	for _, m := range bothModes {
		d, parts, err := followAll(t, cat(mono, stereo, mono), m.opts...)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		if len(parts) != 3 || parts[0].ch != 1 || parts[1].ch != 2 || parts[2].ch != 1 {
			t.Fatalf("%s: parts %v", m.name, len(parts))
		}
		if !slices.Equal(parts[0].pcm, wantMono) {
			t.Fatalf("%s: first mono part differs from decoding it alone", m.name)
		}
		got := parts[1].pcm
		if len(got) != len(wantStereo) {
			t.Fatalf("%s: stereo part has %d values, want %d", m.name, len(got), len(wantStereo))
		}
		for i := range got {
			if (i%2 == 1 || i >= 2*2*1152) && got[i] != wantStereo[i] {
				t.Fatalf("%s: stereo part value %d = %v, want %v", m.name, i, got[i], wantStereo[i])
			}
		}
		if got := parts[2].pcm; len(got) != len(wantMono) || !slices.Equal(got[2*1152:], wantMono[2*1152:]) {
			t.Fatalf("%s: second mono part differs from decoding it alone after two frames", m.name)
		}
		if r := d.Report(); !r.Clean() || r.AudioFrames != 90 {
			t.Fatalf("%s: report %+v, want clean with 90 frames", m.name, r)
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

// 不传 FollowFormat 时行为不变:格式不同的帧在严格模式是 UnsupportedError,在宽松模式
// 被跳过。
func TestFormatChangeWithoutFollowFormat(t *testing.T) {
	mono := segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 30)
	stereo := segment(t, "sine440-stereo-44k1-cbr192-shine.mp3", 30)
	data := cat(mono, stereo)
	var u *UnsupportedError
	if _, _, err := decodeMode(t, bytes.NewReader(data), Strict()); !errors.As(err, &u) {
		t.Fatalf("strict: err=%v, want UnsupportedError", err)
	}
	d, pcm, err := decodeMode(t, bytes.NewReader(data), lenient())
	if err != nil || d.Channels() != 1 || len(pcm) != 30*1152 {
		t.Fatalf("lenient: %d values, %d ch, err=%v, want the 30 mono frames only", len(pcm), d.Channels(), err)
	}
}

// 格式变化之后,缓冲不足新格式的一个采样帧时照常返回 ErrSmallBuffer。
func TestFollowFormatSmallBuffer(t *testing.T) {
	ctx := context.Background()
	data := cat(segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 3), segment(t, "sine440-stereo-44k1-cbr192-shine.mp3", 3))
	d, err := NewDecoder(ctx, bytes.NewReader(data), FollowFormat())
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float64, 1)
	total := 0
	for {
		n, err := d.ReadPCM(ctx, buf)
		total += n
		if errors.Is(err, ErrFormatChanged) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if total != 3*1152 || d.Channels() != 2 {
		t.Fatalf("%d mono sample frames before the change, %d channels after, want 3456 and 2", total, d.Channels())
	}
	if _, err := d.ReadPCM(ctx, buf); !errors.Is(err, ErrSmallBuffer) {
		t.Fatalf("one-value buffer for stereo: err=%v, want ErrSmallBuffer", err)
	}
	if n, err := d.ReadPCM(ctx, make([]float64, 2)); n != 1 || err != nil {
		t.Fatalf("two-value buffer: (%d, %v), want (1, nil)", n, err)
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
