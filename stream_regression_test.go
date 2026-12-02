package gl3d

import (
	"errors"
	"fmt"
	"io"
	"testing"
)

// finalErrorReader 真正将最后一批数据与指定错误同返,区别于 bytes.Reader
// 先返回 (n, nil)、下次调用才返回 (0, io.EOF) 的行为。
type finalErrorReader struct {
	data  []byte
	chunk int
	err   error
}

func (r *finalErrorReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := copy(p[:min(len(p), r.chunk)], r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}

// 单帧后接 ID3v1 的各种结尾。只有一帧时,首帧要么由帧头到齐前的流结束确认,要么由
// 恰好以流结束收尾的完整 ID3v1 确认,因为 3 字节标识不足以排除伪同步。残缺标签或标签后
// 另有数据时两种模式都找不到音频。帧尾之后是无法识别的数据时,严格模式不交付这一帧,
// 宽松模式交付并记入报告。
func TestSingleFrameID3v1Boundary(t *testing.T) {
	frame := repeatFrames(mkHeader(3, 1, 1, 9, 0, 0, 0, 0, 0), 417, 1)
	for _, tc := range []struct {
		name   string
		tail   []byte
		want   string // 严格模式的结果
		frames int64  // 严格模式交付的采样帧数
	}{
		{"no tag", nil, "ok", 1152},
		{"one byte", []byte("T"), "corrupt", 0},
		{"two bytes", []byte("TA"), "corrupt", 0},
		{"magic only", id3v1Tag()[:3], "truncated", 1152},
		{"partial tag", id3v1Tag()[:127], "noaudio", 0},
		{"complete tag", id3v1Tag(), "ok", 1152},
		{"tag then junk", append(id3v1Tag(), 1), "noaudio", 0},
	} {
		for _, chunk := range []int{1, 4096} {
			t.Run(fmt.Sprintf("%s/chunk%d", tc.name, chunk), func(t *testing.T) {
				data := append(append([]byte(nil), frame...), tc.tail...)
				d, err := drain(t, &finalErrorReader{data: data, chunk: chunk, err: io.EOF})
				if got := errClass(err); got != tc.want {
					t.Fatalf("strict: err=%v (%s), want %s", err, got, tc.want)
				}
				if tc.want == "noaudio" {
					if d != nil {
						t.Fatal("strict: ErrNoAudio from ReadPCM, want it from NewDecoder")
					}
				} else if got := d.Frames(); got != tc.frames {
					t.Fatalf("strict: Frames()=%d, want %d", got, tc.frames)
				}
				d, _, err = decodeMode(t, &finalErrorReader{data: data, chunk: chunk, err: io.EOF})
				if tc.want == "noaudio" {
					if !errors.Is(err, ErrNoAudio) || d != nil {
						t.Fatalf("lenient: err=%v, want ErrNoAudio from NewDecoder", err)
					}
					return
				}
				if err != nil || d.Frames() != 1152 || d.Report().Clean() != (tc.want == "ok") {
					t.Fatalf("lenient: Frames()=%d err=%v clean=%v, want 1152, no error and clean only without an anomaly", d.Frames(), err, d.Report().Clean())
				}
			})
		}
	}
}

// LAME 扩展的编码器字段:空串、全空格、中间有 NUL 或控制字符的被拒,不足 36 字节也不算。
func TestLAMEEncoderField(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"", false},
		{"         ", false},
		{"LAME\x003.1", false},
		{"LAME\n3.1", false},
		{"LAME\xff3.1", false},
		{"LAME3.100", true},
		{"Lavf61.7", true},
		{"Lavc62.11", true},
		{"GOGO3.13", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := make([]byte, 36)
			copy(b, tc.name)
			if _, ok := parseLAMETag(b); ok != tc.want {
				t.Fatalf("parseLAMETag(%q) ok=%v, want %v", tc.name, ok, tc.want)
			}
		})
	}
	t.Run("shorter than 36 bytes", func(t *testing.T) {
		if _, ok := parseLAMETag(make([]byte, 10)); ok {
			t.Fatal("too short, want absent")
		}
	})
}
