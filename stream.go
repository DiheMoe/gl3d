package gl3d

import (
	"context"
	"fmt"
	"io"
)

// streamBufSize 是输入缓冲的容量,也就是单次 fill 能要求的最大字节数。正常解码只需
// 容纳一个最大帧(表内码率不超过 1441 B,free format 不超过 4097 B)加确认下一帧同步位的
// 4 B。最大的请求见下面的编译期检查。同步搜索的 64 KiB 预算按丢弃的字节计,与缓冲大小
// 无关。
const streamBufSize = 16 << 10

// 编译期检查:最大的几个 fill 请求放得下。free format 首帧的确认要看两个最长的帧、两个
// 帧头与识别标签的字节。在一个 free format 帧内找重新同步的候选要看这一帧加 resyncWindow。
// Lyrics3 v1 要看到正文的结尾标记。
const (
	_ = uint(streamBufSize - (2*maxFreeFrameSize + 8 + tagProbeSize))
	_ = uint(streamBufSize - (2*(maxFreeFrameSize+1) + tagProbeSize))
	_ = uint(streamBufSize - (len("LYRICSBEGIN") + lyrics3v1Max + len("LYRICSEND")))
)

// stream 在调用方的 io.Reader 上提供有界缓冲,正确处理该接口的边角行为:
// 短读、数据与 EOF 或错误同时返回(数据先用,错误等缓冲耗尽后再上报)、
// 以及连续无进展读取。
type stream struct {
	r    io.Reader
	back []byte // 固定容量的底层缓冲
	buf  []byte // 未消费字节,始终是 back 的子切片。drop 只前移起点
	off  int64  // buf[0] 在流中的绝对偏移
	eof  bool   // 底层已返回 EOF
	err  error  // 黏性非 EOF 源错误

	// seekState 记下源能否回退:0 还没有试过,1 能,-1 不能。origin 是流的偏移 0 在源里
	// 的位置,调用方传进来的源不一定停在自己的开头
	seekState int8
	origin    int64
}

func newStream(r io.Reader) stream {
	back := make([]byte, streamBufSize)
	return stream{r: r, back: back, buf: back[:0]}
}

func (s *stream) tell() int64 { return s.off }

// fill 累积缓冲到至少 n 字节。返回 nil 不保证凑满 n(EOF 时凑不满),调用方
// 须检查 len(s.buf)。取消与源错误只在缓冲不足以满足 n 时向上返回。
func (s *stream) fill(ctx context.Context, n int) error {
	if n > len(s.back) {
		return fmt.Errorf("gl3d: internal: buffer request %d exceeds capacity %d", n, len(s.back))
	}
	if len(s.buf) < n && cap(s.buf) < n {
		// 起点之后的空间凑不满 n,所以把未消费字节搬回缓冲起点
		s.buf = s.back[:copy(s.back, s.buf)]
	}
	idle := 0
	for len(s.buf) < n && !s.eof && s.err == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		m, err := s.r.Read(s.buf[len(s.buf):cap(s.buf)])
		if m > 0 {
			s.buf = s.buf[:len(s.buf)+m]
			idle = 0
		} else if err == nil {
			idle++
			if idle >= 100 {
				s.err = io.ErrNoProgress
			}
		}
		if err == io.EOF {
			s.eof = true
		} else if err != nil {
			s.err = err
		}
	}
	if len(s.buf) < n && s.err != nil {
		return s.err
	}
	return nil
}

func (s *stream) drop(n int) {
	s.off += int64(n)
	s.buf = s.buf[n:]
}

// skip 分块丢弃接下来的 n 字节,内存占用与 n 无关。流在跳完之前结束则返回
// false(其余错误为取消或源读取错误)。
func (s *stream) skip(ctx context.Context, n int64) (bool, error) {
	for n > 0 {
		chunk := int(min(n, int64(len(s.back))))
		if err := s.fill(ctx, chunk); err != nil {
			return false, err
		}
		if len(s.buf) == 0 {
			return false, nil
		}
		m := min(chunk, len(s.buf))
		s.drop(m)
		n -= int64(m)
	}
	return true, nil
}

// maySeek 报告源是否实现了 io.Seeker。它不调用源,所以顺序解码时可以随便问。
func (s *stream) maySeek() bool {
	_, ok := s.r.(io.Seeker)
	return ok
}

// seekable 报告源能否回退。实现了 io.Seeker 还不够,管道上的文件也实现了它,有的源只能
// 报告位置而不能移动。所以第一次问到时先向源查询当前位置,再定位到这个位置上,两步都
// 成功才算能回退,同时由查到的位置算出 origin。
func (s *stream) seekable() bool {
	if s.seekState == 0 {
		s.seekState = -1
		if sk, ok := s.r.(io.Seeker); ok {
			// 源停在已读到的数据之后,也就是流的偏移 s.off+len(s.buf) 处
			if cur, err := sk.Seek(0, io.SeekCurrent); err == nil {
				if _, err := sk.Seek(cur, io.SeekStart); err == nil {
					s.origin, s.seekState = cur-s.off-int64(len(s.buf)), 1
				}
			}
		}
	}
	return s.seekState > 0
}

// seekTo 把读取位置移到流中的偏移 off。off 落在缓冲里时只前移缓冲的起点,任何源都可以。
// 否则源必须能回退,不然返回 ErrNotSeekable,位置不变。源定位成功之后,此前的源错误
// 不再保留,因为源已经回到出错处之前,再读到那里时它会再报一次。源定位失败成为黏性
// 错误,因为此后源的位置不再可知。
func (s *stream) seekTo(off int64) error {
	if off >= s.off && off <= s.off+int64(len(s.buf)) {
		s.drop(int(off - s.off))
		return nil
	}
	if !s.seekable() {
		return ErrNotSeekable
	}
	if _, err := s.r.(io.Seeker).Seek(s.origin+off, io.SeekStart); err != nil {
		s.err = err
		return err
	}
	s.buf, s.off, s.eof, s.err = s.back[:0], off, false, nil
	return nil
}
