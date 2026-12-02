package gl3d

// Option 是 NewDecoder 的选项。
type Option func(*config)

type config struct {
	strict bool // 零值即宽松模式
	follow bool
}

// Strict 选择严格模式。严格模式下,码流的结构异常都以错误终止解码,
// 即宽松模式下 Report().Clean() 为假的各种情形。
// 开头的 ID3v2 与音频之后可识别的标签是正常结构。
// 不传选项时是宽松模式。
func Strict() Option {
	return func(c *config) { c.strict = true }
}

// FollowFormat 让解码器跟随流中途的格式变化,也就是 MPEG 版本、采样率或声道数的变化。
// 格式变化处 ReadPCM 返回一次 ErrFormatChanged,此前的采样已经全部交付,此后
// SampleRate 与 Channels 给出新格式。不传这个选项时,格式与首帧不同的帧在严格模式是
// UnsupportedError,在宽松模式被跳过。
//
// 格式不同的帧要由紧跟它的下一帧确认:下一帧的格式与它相同,或者它后面是流的结尾或可
// 识别的标签。得不到确认的帧多半是帧头损坏,仍按不传这个选项时处理。free format 的流
// 里,新格式的帧长要与原来相同,下一帧才找得到。只有声道数变化时,
// 各声道的滤波器状态与 bit reservoir 延续,与参考解码器相同。版本或采样率变化时,
// 解码状态全部复位,因为那是另一条流的开头。
func FollowFormat() Option {
	return func(c *config) { c.follow = true }
}
