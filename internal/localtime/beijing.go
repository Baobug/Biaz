package localtime

import "time"

var Beijing = func() *time.Location {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*60*60)
	}
	return zone
}()

// The fixed nanosecond width keeps lexical order equal to chronological order
// for stamps sharing the offset, so text ORDER BY on stored stamps stays correct.
const stampLayout = "2006-01-02T15:04:05.000000000+08:00"

func StampAt(value time.Time) string { return value.In(Beijing).Format(stampLayout) }
func Stamp() string                  { return StampAt(time.Now()) }

// After compares instants, so Beijing and legacy UTC stamps order correctly.
// Unparsable values fall back to lexical order; an empty stamp is never after another.
func After(a, b string) bool {
	x, e1 := time.Parse(time.RFC3339Nano, a)
	y, e2 := time.Parse(time.RFC3339Nano, b)
	if e1 != nil || e2 != nil {
		return a > b
	}
	return x.After(y)
}

func Display(stamp string) string {
	if stamp == "" {
		return "—"
	}
	value, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return stamp
	}
	return value.In(Beijing).Format("2006-01-02 15:04:05 北京时间")
}

// Short is the Beijing wall clock to the minute, for tables and captions. An
// empty or unparsable stamp yields an empty string.
func Short(stamp string) string {
	value, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return ""
	}
	return value.In(Beijing).Format("2006-01-02 15:04")
}

func Prompt() string {
	return "\n## 时间约定\n当前北京时间：" + time.Now().In(Beijing).Format("2006-01-02 15:04:05 +08:00") + "。面向用户的日期、时间、报告和日志统一使用北京时间（Asia/Shanghai / UTC+8），不使用美国时区。原始 ISO 时间戳须按其时区换算；实时值可调用 current_time。\n"
}
