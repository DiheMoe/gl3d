package gl3d

import (
	"bytes"
	"context"
	"testing"
)

// lameStream 返回首帧是 Xing 标签帧、其后的帧使用 bit reservoir 的 MPEG-1 流,
// 以及各音频帧的起点与一个回指上一帧数据的帧(main_data_begin 非零)的序号。
func lameStream(t *testing.T) (data []byte, starts []int, k int) {
	t.Helper()
	data = readCorpus(t, "pluck-stereo-44k1-abr128-lame.mp3")
	starts, _ = audioFrames(t, data)
	if len(starts) == 0 || starts[0] == 0 {
		t.Fatal("fixture: no tag frame before the audio frames")
	}
	for k = 10; k < len(starts)-10; k++ {
		h, err := parseFrameHeader([4]byte(data[starts[k]:]))
		if err != nil {
			t.Fatal(err)
		}
		si := data[starts[k]+4:]
		if h.hasCRC {
			si = si[2:]
		}
		if int(si[0])<<1|int(si[1])>>7 != 0 { // MPEG-1 的 main_data_begin 占 9 位
			return data, starts, k
		}
	}
	t.Fatal("fixture: no frame uses the bit reservoir")
	return nil, nil, 0
}

// checkGapOnlyAt 以宽松模式的分帧层读完 data,断言共 n 个音频帧、只有第 k 帧带断档标记。
func checkGapOnlyAt(t *testing.T, data []byte, n, k int) {
	t.Helper()
	fr := newFramer(bytes.NewReader(data), false, false)
	if _, err := fr.open(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		af, err := fr.next(context.Background())
		if err == errEndOfAudio {
			if i != n {
				t.Fatalf("%d audio frames, want %d", i, n)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if af.gap != (i == k) {
			t.Fatalf("frame %d: gap=%v", i, af.gap)
		}
	}
}

// 一串标签之后紧跟标签帧:标签与标签帧都在流中间,各算一个。第一处异常是那串标签的
// 起点,断档标记只落在标签帧之后的那一帧。
func TestMidstreamTagRunThenTagFrame(t *testing.T) {
	x, starts, k := lameStream(t)
	data := cat(x[:starts[k]], id3v2Tag(100), x[:starts[0]], x[starts[k]:])

	t.Run("lenient", func(t *testing.T) {
		d, _, err := decodeMode(t, bytes.NewReader(data), lenient())
		if err != nil {
			t.Fatal(err)
		}
		first := Issue{Kind: IssueCorrupt, Frame: int64(k), Offset: int64(starts[k])}
		if r := d.Report(); r.MidstreamTags != 2 || r.First == nil || *r.First != first || r.TrailingTags != 0 {
			t.Fatalf("report %+v, first %+v, want 2 mid-stream tags and first %+v", r, r.First, first)
		}
	})

	t.Run("gap flag", func(t *testing.T) { checkGapOnlyAt(t, data, len(starts), k) })
}

// 标签帧在帧头(及 CRC)与标识之间不放 side information。音频帧的主数据恰好以
// 标识开头时不算标签帧。
func TestTagFrameMagic(t *testing.T) {
	mono := mkHeader(3, 1, 1, 9, 0, 0, 3, 0, 0)    // MPEG-1 单声道 128k 44.1k:417 B,side info 17 B
	monoCRC := mkHeader(3, 1, 0, 9, 0, 0, 3, 0, 0) // 同上,带 CRC
	build := func(h [4]byte, off int, magic string, poke int) []byte {
		b := make([]byte, 417)
		copy(b, h[:])
		copy(b[off:], magic)
		if poke > 0 {
			b[poke] = 1
		}
		return b
	}
	for _, tc := range []struct {
		name  string
		frame []byte
		want  string
	}{
		{"Info", build(mono, 4+17, "Info", 0), "Info"},
		{"Xing", build(mono, 4+17, "Xing", 0), "Xing"},
		{"VBRI", build(mono, 36, "VBRI", 0), "VBRI"},
		{"Info with CRC", build(monoCRC, 4+17, "Info", 4), "Info"}, // CRC 字段不必为零
		{"Info after side information", build(mono, 4+17, "Info", 10), ""},
		{"VBRI after non-zero bytes", build(mono, 36, "VBRI", 30), ""},
		{"no magic", build(mono, 4+17, "Abcd", 0), ""},
	} {
		h, err := parseFrameHeader([4]byte(tc.frame))
		if err != nil {
			t.Fatal(err)
		}
		if got := tagFrameMagic(tc.frame, h); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// 帧小得容不下 VBRI 的定长部分(26 字节)时,帧头后 32 字节处的 "VBRI" 只是音频数据。
// 首帧与流中间的帧按同一条规则判断,不会一处当标签帧、另一处当音频。
func TestTinyFrameHoldingMagicBytesIsAudio(t *testing.T) {
	h := mkHeader(2, 1, 1, 2, 0, 0, 3, 0, 0) // MPEG-2 单声道 16 kbps 22.05 kHz:52 字节,36+26 > 52
	frame := make([]byte, 52)
	copy(frame, h[:])
	copy(frame[36:], "VBRI")
	data := bytes.Repeat(frame, 4)
	for _, m := range []struct {
		name string
		opts []Option
	}{{"strict", []Option{Strict()}}, {"lenient", []Option{lenient()}}} {
		t.Run(m.name, func(t *testing.T) {
			d, _, err := decodeMode(t, bytes.NewReader(data), m.opts...)
			if err != nil {
				t.Fatal(err)
			}
			if r := d.Report(); !r.Clean() || r.AudioFrames != 4 || r.MidstreamTags != 0 || d.hasVBRI {
				t.Fatalf("report %+v, VBRI %v: want 4 audio frames and no tag frame", r, d.hasVBRI)
			}
		})
	}
}
