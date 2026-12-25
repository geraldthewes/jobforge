package server

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func TestLogMonitorTick(t *testing.T) {
	for _, tt := range []struct {
		name       string
		level      logrus.Level
		duration   time.Duration
		activeJobs int
		want       []string // empty: nothing is logged
	}{
		{"fast_at_default_level", logrus.InfoLevel, 1200 * time.Millisecond, 3, nil},
		{"fast_at_debug_level", logrus.DebugLevel, 1200 * time.Millisecond, 3, []string{"level=debug", "active_jobs=3", "duration_ms=1200"}},
		{"idle_at_debug_level", logrus.DebugLevel, time.Millisecond, 0, nil},
		{"slow_at_default_level", logrus.InfoLevel, monitorInterval, 40, []string{"level=warning", "active_jobs=40", "duration_ms=5000"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newFakeServer(t, "succeeded")
			var log bytes.Buffer
			s.logger.SetOutput(&log)
			s.logger.SetLevel(tt.level)
			s.logMonitorTick(tt.duration, tt.activeJobs)
			if len(tt.want) == 0 && log.Len() > 0 {
				t.Errorf("logMonitorTick(%s, %d) logged %q, want nothing", tt.duration, tt.activeJobs, log.String())
			}
			for _, want := range tt.want {
				if !strings.Contains(log.String(), want) {
					t.Errorf("logMonitorTick(%s, %d) logged %q, want %s", tt.duration, tt.activeJobs, log.String(), want)
				}
			}
		})
	}
}
