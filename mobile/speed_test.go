//go:build linux

package mobile

import (
	"encoding/json"
	"testing"
	"time"
)

type speedAnswer struct {
	OK       bool    `json:"ok"`
	DownMbit float64 `json:"down_mbit"`
	UpMbit   float64 `json:"up_mbit"`
	MS       float64 `json:"ms"`
	Carrier  string  `json:"carrier"`
	Error    string  `json:"error"`
}

func TestSpeedTestMeasuresBothDirections(t *testing.T) {
	code := exitFor(t)
	var r speedAnswer
	t0 := time.Now()
	if err := json.Unmarshal([]byte(SpeedTest(profileJSON(t, map[string]any{"code": code}), nil)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || !r.OK || r.DownMbit <= 0 || r.UpMbit <= 0 || r.MS <= 0 || r.Carrier == "" {
		t.Fatalf("speed test of a live exit: %+v", r)
	}
	if time.Since(t0) > speedBudget {
		t.Fatalf("took %v", time.Since(t0))
	}
}

// "speed_bytes" caps the data of the whole test; a small cap still gives a figure.
func TestSpeedTestWithAByteCap(t *testing.T) {
	code := exitFor(t)
	var r speedAnswer
	if err := json.Unmarshal([]byte(SpeedTest(profileJSON(t, map[string]any{"code": code, "speed_bytes": 512 << 10}), nil)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || !r.OK || r.DownMbit <= 0 || r.UpMbit <= 0 {
		t.Fatalf("speed test with a cap: %+v", r)
	}
}

// "speed_dir": "down" measures the download only: no upload figure, and no upload traffic.
func TestSpeedTestDownloadOnly(t *testing.T) {
	code := exitFor(t)
	var r speedAnswer
	if err := json.Unmarshal([]byte(SpeedTest(profileJSON(t, map[string]any{"code": code, "speed_bytes": 512 << 10, "speed_dir": "down"}), nil)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || !r.OK || r.DownMbit <= 0 || r.UpMbit != 0 {
		t.Fatalf("download-only speed test: %+v", r)
	}
}

func TestSpeedTestErrors(t *testing.T) {
	var r speedAnswer
	if err := json.Unmarshal([]byte(SpeedTest(`{"code":"x"}`, nil)), &r); err != nil || r.Error == "" || r.OK {
		t.Fatalf("bad code: %+v %v", r, err)
	}
	code := exitFor(t)
	r = speedAnswer{}
	if err := json.Unmarshal([]byte(SpeedTest(profileJSON(t, map[string]any{"code": code, "connect": "127.0.0.1:1"}), nil)), &r); err != nil || r.Error == "" || r.OK {
		t.Fatalf("dead edge: %+v %v", r, err)
	}
}

func TestSpeedCancelEndsARunningTest(t *testing.T) {
	// SpeedCancel with nothing running is harmless
	SpeedCancel()
	code := exitFor(t)
	done := make(chan speedAnswer, 1)
	go func() {
		var r speedAnswer
		_ = json.Unmarshal([]byte(SpeedTest(profileJSON(t, map[string]any{"code": code}), nil)), &r)
		done <- r
	}()
	// cancel repeatedly until the run (which may not have registered yet) has been hit, or it finished first
	deadline := time.After(10 * time.Second)
	for {
		SpeedCancel()
		select {
		case r := <-done:
			if r.OK && r.Error != "" {
				t.Fatalf("inconsistent answer %+v", r)
			}
			return
		case <-deadline:
			t.Fatal("SpeedTest did not return after SpeedCancel")
		case <-time.After(time.Millisecond):
		}
	}
}
