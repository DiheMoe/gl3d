package gl3d

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

// asFreeFormat 把一条固定码率的流改写成 free format:每个帧头的码率序号改为 0,帧长
// 不变。带 CRC 的帧重算 CRC,Info 帧的 LAME 标签 CRC 也重算,因为两者都覆盖帧头。
func asFreeFormat(t *testing.T, data []byte) []byte {
	t.Helper()
	out := bytes.Clone(data)
	p := 0
	if len(out) >= 10 && string(out[:3]) == "ID3" {
		size, footer, err := parseID3v2Header([10]byte(out[:10]))
		if err != nil {
			t.Fatal(err)
		}
		p = size
		if footer {
			p += 10
		}
	}
	for first := true; p+4 <= len(out); first = false {
		h, err := parseFrameHeader([4]byte(out[p:]))
		if err != nil || p+h.frameSize > len(out) {
			break
		}
		frame := out[p : p+h.frameSize]
		frame[2] &= 0x0F
		if h.hasCRC {
			binary.BigEndian.PutUint16(frame[4:], crc16Update(crc16(frame[2:4]), frame[6:6+h.sideInfoSize]))
		}
		if first {
			if magic, off := metaMagic(frame, h); magic == "Info" || magic == "Xing" {
				if _, lameOff, err := parseXing(frame[off:]); err == nil {
					if _, ok := parseLAMETag(frame[off+lameOff:]); ok {
						setLAMETagCRC(frame, off+lameOff)
					}
				}
			}
		}
		p += h.frameSize
	}
	return out
}

// free format 只是帧头不给帧长,帧的内容与表内码率的帧相同。所以把固定码率的流改写成
// free format 之后,两种模式的输出、长度与报告都必须和原来的流一样。用例覆盖 MPEG-1、
// MPEG-2 与 MPEG-2.5,单声道,带 padding 的帧长交替,带 CRC 的帧,以及带 LAME 标签的流。
func TestFreeFormatDecodesLikeTableBitrate(t *testing.T) {
	for _, name := range []string{
		"sine440-stereo-44k1-cbr192-shine.mp3",
		"sine880-mono-44k1-cbr96-shine.mp3",
		"sine440-stereo-44k1-cbr192.mp3",
		"sine330-stereo-22k05-cbr64.mp3",
		"pluck-stereo-32k-cbr96-crc-lame.mp3",
		"pluck-stereo-8k-cbr16-lame.mp3",
	} {
		orig := readCorpus(t, name)
		free := asFreeFormat(t, orig)
		if bytes.Equal(orig, free) {
			t.Fatalf("%s: nothing rewritten", name)
		}
		for _, m := range bothModes {
			want, wantPCM, err := decodeMode(t, bytes.NewReader(orig), m.opts...)
			if err != nil {
				t.Fatalf("%s %s: original: %v", name, m.name, err)
			}
			got, gotPCM, err := decodeMode(t, bytes.NewReader(free), m.opts...)
			if err != nil {
				t.Fatalf("%s %s: free format: %v", name, m.name, err)
			}
			if !slices.Equal(gotPCM, wantPCM) {
				t.Fatalf("%s %s: free format decodes to %d values, original to %d, or the samples differ", name, m.name, len(gotPCM), len(wantPCM))
			}
			if g, w := got.Report(), want.Report(); !g.Clean() || g.AudioFrames != w.AudioFrames || g.DeclaredFrames != w.DeclaredFrames || got.Trimmed() != want.Trimmed() {
				t.Fatalf("%s %s: report %+v, original %+v", name, m.name, g, w)
			}
		}
	}
}

// free format 的帧长靠相邻帧头的间距确定,所以只有一个帧的流定不出帧长,按没有音频处理。
// 两个帧的流可以解码。
func TestFreeFormatNeedsTwoFrames(t *testing.T) {
	h := mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0)
	for _, m := range bothModes {
		if _, err := NewDecoder(context.Background(), bytes.NewReader(repeatFrames(h, 500, 1)), m.opts...); !errors.Is(err, ErrNoAudio) {
			t.Fatalf("%s: one frame: err=%v, want ErrNoAudio", m.name, err)
		}
		d, pcm, err := decodeMode(t, bytes.NewReader(repeatFrames(h, 500, 2)), m.opts...)
		if err != nil || len(pcm) != 2*1152*2 || !d.Report().Clean() {
			t.Fatalf("%s: two frames: %d values, err=%v", m.name, len(pcm), err)
		}
	}
}

// free format 的流里,宽松模式照样越过垃圾重新同步,严格模式照样报错。帧长大于表内码率
// 的最大帧长时也是如此。
func TestFreeFormatResync(t *testing.T) {
	orig := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	free := asFreeFormat(t, orig)
	starts, _ := audioFrames(t, orig)
	_, wantPCM, err := decodeMode(t, bytes.NewReader(orig), Strict())
	if err != nil {
		t.Fatal(err)
	}
	damaged := cat(free[:starts[40]], noSync(300), free[starts[40]:])
	var c *CorruptError
	if _, _, err := decodeMode(t, bytes.NewReader(damaged), Strict()); !errors.As(err, &c) {
		t.Fatalf("strict: err=%v, want CorruptError", err)
	}
	d, pcm, err := decodeMode(t, bytes.NewReader(damaged), lenient())
	if err != nil {
		t.Fatal(err)
	}
	if r := d.Report(); r.SkippedBytes != 300 || r.Resyncs != 1 || len(pcm) != len(wantPCM) {
		t.Fatalf("lenient: %d values (want %d), report %+v", len(pcm), len(wantPCM), r)
	}

	// 3000 字节的帧,超过表内码率的最大帧长 1441
	h := mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0)
	big := repeatFrames(h, 3000, 12)
	damaged = cat(big[:5*3000], noSync(500), big[5*3000:])
	d, pcm, err = decodeMode(t, bytes.NewReader(damaged), lenient())
	if err != nil {
		t.Fatal(err)
	}
	if r := d.Report(); r.AudioFrames != 12 || r.SkippedBytes != 500 || len(pcm) != 12*1152*2 {
		t.Fatalf("large frames: %d values, report %+v", len(pcm), r)
	}
}

// 不是 free format 的流里出现 free format 的帧,仍然算格式不同:严格模式报不支持,宽松
// 模式跳过。反过来也一样。
func TestFreeFormatDoesNotMixWithTableBitrate(t *testing.T) {
	orig := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	free := asFreeFormat(t, orig)
	starts, end := audioFrames(t, orig)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"free frames in a table-bitrate stream", cat(orig[:starts[30]], free[starts[30]:starts[40]], orig[starts[40]:end])},
		{"table-bitrate frames in a free format stream", cat(free[:starts[30]], orig[starts[30]:starts[40]], free[starts[40]:end])},
	} {
		var u *UnsupportedError
		if _, _, err := decodeMode(t, bytes.NewReader(tc.data), Strict()); !errors.As(err, &u) {
			t.Fatalf("%s: strict err=%v, want UnsupportedError", tc.name, err)
		}
		d, _, err := decodeMode(t, bytes.NewReader(tc.data), lenient())
		if err != nil {
			t.Fatalf("%s: lenient: %v", tc.name, err)
		}
		if r := d.Report(); r.AudioFrames != int64(len(starts)-10) || r.First == nil || r.First.Kind != IssueUnsupported {
			t.Fatalf("%s: lenient report %+v, want %d frames and an unsupported issue", tc.name, r, len(starts)-10)
		}
	}
}

// free format 的帧长放不下帧头、CRC 与 side information 时,这个帧头不是有效的帧。
// 首帧带 padding 而刚好放得下、其后不带 padding 的帧放不下的流,不能按这个帧长接受。
// 帧长刚好够用的流里,带 CRC 的帧多出两个字节也放不下,按损坏的帧头处理。
func TestFreeFormatFrameTooShortForSideInfo(t *testing.T) {
	padded := mkHeader(3, 1, 1, 0, 0, 1, 0, 0, 0)
	plain := mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0)
	withCRC := mkHeader(3, 1, 0, 0, 0, 0, 0, 0, 0)

	// MPEG-1 立体声的帧头加 side information 是 36 字节。任何输出都可以,但不能 panic
	short := cat(repeatFrames(padded, 36, 1), repeatFrames(plain, 35, 12))
	for _, m := range bothModes {
		decodeMode(t, bytes.NewReader(short), m.opts...)
		followAll(t, short, m.opts...)
	}

	data := cat(repeatFrames(plain, 36, 5), repeatFrames(withCRC, 36, 1), repeatFrames(plain, 36, 5))
	var c *CorruptError
	if _, _, err := decodeMode(t, bytes.NewReader(data), Strict()); !errors.As(err, &c) {
		t.Fatalf("strict: err=%v, want CorruptError for the frame that cannot hold its CRC", err)
	}
	d, pcm, err := decodeMode(t, bytes.NewReader(data), lenient())
	if err != nil {
		t.Fatal(err)
	}
	if r := d.Report(); r.AudioFrames != 10 || len(pcm) != 10*1152*2 || r.Clean() {
		t.Fatalf("lenient: %d values, report %+v, want the 10 valid frames and an issue", len(pcm), r)
	}

	// 跟随格式变化时,换到 side information 更长的格式而帧长放不下,同样不能 panic
	mono := mkHeader(3, 1, 1, 0, 0, 0, 3, 0, 0)
	change := cat(repeatFrames(mono, 30, 6), repeatFrames(plain, 30, 6))
	for _, m := range bothModes {
		followAll(t, change, m.opts...)
	}
}
