package gl3d

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

func id3v1Tag() []byte {
	tag := make([]byte, 128)
	copy(tag, "TAG")
	copy(tag[3:], "gl3d")
	return tag
}

// 表 0 及缺失 reservoir 的静音路径可以不读位,仍须拒绝超过窗口的总预算。宽松模式与
// side info 非法同样处理,也就是丢弃这一帧,后面的帧照常解码。
func TestFrameRejectsImpossibleMainDataBudget(t *testing.T) {
	for _, missing := range []int{0, 511} {
		data := repeatFrames(mkHeader(3, 1, 1, 9, 0, 0, 0, 0, 0), 417, 2)
		si := data[4:36]
		setBits(si, 0, 9, missing)
		for i := range 4 {
			setBits(si, 20+i*59, 12, 4095)
			setBits(si, 20+i*59+12, 9, 288)
		}
		d, err := drain(t, bytes.NewReader(data))
		var corrupt *CorruptError
		if !errors.As(err, &corrupt) || corrupt.Frame != 0 {
			t.Fatalf("missing=%d: error=%v, want CorruptError at frame 0", missing, err)
		}
		if d.Frames() != 0 || d.DecodedFrames() != 0 {
			t.Fatalf("missing=%d: accepted impossible main data", missing)
		}
		d, _, err = decodeMode(t, bytes.NewReader(data))
		if err != nil || d.Frames() != 1152 {
			t.Fatalf("missing=%d lenient: delivered %d frames, err=%v; want 1152 and no error", missing, d.Frames(), err)
		}
		rep := d.Report()
		if f := rep.First; rep.DroppedFrames != 1 || f == nil || f.Kind != IssueCorrupt || f.Frame != 0 {
			t.Fatalf("missing=%d lenient: report %+v, first %+v; want frame 0 dropped as corrupt", missing, rep, f)
		}
	}
}

// drain 以严格模式解码到流结束并返回解码器。io.EOF 视为正常结束,其他错误原样返回。
func drain(t *testing.T, r io.Reader) (*Decoder, error) {
	t.Helper()
	d, err := NewDecoder(context.Background(), r, Strict())
	if err != nil {
		return nil, err
	}
	buf := make([]float64, 4096)
	for {
		n, err := d.ReadPCM(context.Background(), buf)
		if err == io.EOF {
			return d, nil
		}
		if err != nil {
			return d, err
		}
		if n == 0 {
			t.Fatal("no progress: (0, nil)")
		}
	}
}

// setBits 把 v 的低 n 位(MSB 优先)写入 b 的第 pos 位起。
func setBits(b []byte, pos, n, v int) {
	for i := 0; i < n; i++ {
		bit := byte(v>>(n-1-i)) & 1
		idx, shift := (pos+i)/8, 7-(pos+i)%8
		b[idx] = b[idx]&^(1<<shift) | bit<<shift
	}
}
