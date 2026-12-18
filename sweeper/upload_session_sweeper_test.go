package sweeper

import (
	"testing"
	"time"

	"github.com/binary141/avenue/shared"
)

// The upload session sweeper's defaults decide how long a paused upload can
// be resumed, so they're pinned here. Not parallel: t.Setenv.
func TestUploadSessionSweeperDefaults(t *testing.T) {
	t.Setenv(uploadSessionRetentionEnvKey, "")
	t.Setenv(uploadSessionIntervalEnvKey, "")

	tests := []struct {
		name   string
		key    string
		def    time.Duration
		envVal string
		want   time.Duration
	}{
		{name: "retention default is 48h", key: uploadSessionRetentionEnvKey, def: defaultUploadSessionRetention, want: 48 * time.Hour},
		{name: "interval default is 1h", key: uploadSessionIntervalEnvKey, def: defaultUploadSessionInterval, want: time.Hour},
		{name: "retention override", key: uploadSessionRetentionEnvKey, def: defaultUploadSessionRetention, envVal: "2h", want: 2 * time.Hour},
		{name: "interval override", key: uploadSessionIntervalEnvKey, def: defaultUploadSessionInterval, envVal: "30s", want: 30 * time.Second},
		{name: "invalid retention falls back", key: uploadSessionRetentionEnvKey, def: defaultUploadSessionRetention, envVal: "x", want: 48 * time.Hour},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.key, tc.envVal)
			if got := shared.GetEnvDuration(tc.key, tc.def); got != tc.want {
				t.Errorf("%s=%q resolved to %v, want %v", tc.key, tc.envVal, got, tc.want)
			}
		})
	}
}
