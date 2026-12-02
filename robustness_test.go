package gl3d

import (
	"bytes"
	"errors"
	"testing"
)

// errClass 把解码的终止错误归入五类:无音频、不支持、截断、损坏、资源限制。
// 不在这五类中的错误返回 "other: " 加错误文本,会被调用方判为未分类。
func errClass(err error) string {
	var (
		u *UnsupportedError
		t *TruncatedError
		c *CorruptError
		l *LimitError
	)
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrNoAudio):
		return "noaudio"
	case errors.As(err, &u):
		return "unsupported"
	case errors.As(err, &t):
		return "truncated"
	case errors.As(err, &c):
		return "corrupt"
	case errors.As(err, &l):
		return "limit"
	}
	return "other: " + err.Error()
}

// 在短样例的每个字节位置截断,按截断点所在的结构断言结果。帧或标签内部不完整
// 为截断。无可信总长度声明时,恰在帧边界结束是合法短流。有 Xing 帧数声明时,
// 少帧仍是截断。结构位置取自 ffprobe 的包位置与 ID3 头。
func TestTruncationAtEveryByte(t *testing.T) {
	cases := []struct {
		file string
		want func(n int) (class string, frames int64)
	}{
		{
			// ID3v2.4 标签 [0,44),Info 帧 [44,670) 声明 3 帧,音频帧起于 670/1296/1923,止于 2550
			"short-tone-stereo-44k1-cbr192.mp3",
			func(n int) (string, int64) {
				switch {
				case n <= 2: // 空输入或 "I"/"ID" 都不足以识别为标签
					return "noaudio", 0
				case n < 44:
					return "truncated", 0
				case n == 44: // 只有标签
					return "noaudio", 0
				case n < 2550:
					return "truncated", 0
				}
				return "ok", 2205
			},
		},
		{
			// 无标签,30 个 144 B 的帧(包位置 0,144,…,4176)
			"pluck-stereo-8k-cbr16-lame.mp3",
			func(n int) (string, int64) {
				switch {
				case n == 0:
					return "noaudio", 0
				case n%144 == 0:
					return "ok", int64(n/144) * 576
				}
				return "truncated", 0
			},
		},
	}
	for _, tc := range cases {
		data := readCorpus(t, tc.file)
		bad := 0
		for n := 0; n <= len(data); n++ {
			wantClass, wantFrames := tc.want(n)
			d, err := drain(t, bytes.NewReader(data[:n]))
			got := errClass(err)
			if got == wantClass && (got != "ok" || d.Frames() == wantFrames) {
				continue
			}
			if bad++; bad <= 5 {
				t.Errorf("%s[:%d]: %s (%v), want %s", tc.file, n, got, err, wantClass)
			}
		}
		if bad > 5 {
			t.Errorf("%s: %d truncation points misclassified in total", tc.file, bad)
		}
	}
}
