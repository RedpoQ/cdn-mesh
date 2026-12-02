package cfst

import "testing"

func TestAssetNameFollowsARMBuildLevel(t *testing.T) {
	for _, level := range []string{"5", "6", "7"} {
		want := "cfst_linux_armv" + level + ".tar.gz"
		got, err := AssetNameFor("linux", "arm", level+",softfloat")
		if err != nil || got != want {
			t.Fatalf("GOARM=%s: %q %v, want %q", level, got, err, want)
		}
		got, err = AssetNameFor("linux", "armv"+level, "7,hardfloat")
		if err != nil || got != want {
			t.Fatalf("explicit armv%s override: %q %v, want %q", level, got, err, want)
		}
	}
}
