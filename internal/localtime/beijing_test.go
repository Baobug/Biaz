package localtime

import (
	"testing"
	"time"
)

func TestDisplayIsBeijingRegardlessOfLocalMachineZone(t *testing.T) {
	before := time.Local
	time.Local = time.FixedZone("US fixture", -7*60*60)
	defer func() { time.Local = before }()
	if got := Display("2026-10-26T06:06:00Z"); got != "2026-10-26 14:06:00 北京时间" {
		t.Fatal(got)
	}
}

func TestStampIsBeijingWithFixedWidth(t *testing.T) {
	before := time.Local
	time.Local = time.FixedZone("US fixture", -7*60*60)
	defer func() { time.Local = before }()
	value := time.Date(2026, 11, 23, 12, 26, 12, 500000000, time.UTC)
	if got := StampAt(value); got != "2026-11-23T20:26:12.500000000+08:00" {
		t.Fatal(got)
	}
	earlier := StampAt(value.Add(-1500 * time.Millisecond))
	if !(StampAt(value) > earlier) {
		t.Fatal("lexical order must follow chronological order", earlier)
	}
	parsed, err := time.Parse(time.RFC3339Nano, StampAt(value))
	if err != nil || !parsed.Equal(value) {
		t.Fatal(parsed, err)
	}
}

func TestShortIsBeijingToTheMinute(t *testing.T) {
	before := time.Local
	time.Local = time.FixedZone("US fixture", -7*60*60)
	defer func() { time.Local = before }()
	if got := Short("2026-11-23T18:41:07.5Z"); got != "2026-11-24 02:41" {
		t.Fatal(got)
	}
	if got := Short("2026-11-24T09:30:00.123456789+08:00"); got != "2026-11-24 09:30" {
		t.Fatal(got)
	}
	for _, stamp := range []string{"", "not-a-time", "1761280000"} {
		if got := Short(stamp); got != "" {
			t.Fatalf("%q rendered as %q", stamp, got)
		}
	}
}

func TestAfterComparesInstantsAcrossOffsets(t *testing.T) {
	legacy := "2026-11-23T12:00:00.5Z"
	beijing := "2026-11-23T20:30:00.123456789+08:00"
	if !After(beijing, legacy) || After(legacy, beijing) {
		t.Fatal("Beijing stamp is 30 minutes later than the legacy UTC stamp")
	}
	if !After("2026-11-23T20:30:00.5+08:00", "2026-11-23T20:30:00.25+08:00") {
		t.Fatal("RFC3339Nano trims trailing zeros; instants must still decide")
	}
	if After("", legacy) || !After(legacy, "") {
		t.Fatal("an empty stamp is never after another stamp")
	}
	if !After("b", "a") {
		t.Fatal("unparsable stamps fall back to lexical order")
	}
}
