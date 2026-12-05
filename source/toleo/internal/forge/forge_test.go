package forge

import "testing"

func TestAssetName(t *testing.T) {
	tests := map[string]string{
		"toleo_0.1.0_linux_amd64.tar.gz": "toleo_0.1.0_linux_amd64.tar.gz",
		"checksums.txt.minisig":          "checksums.txt.minisig",
		"v1.0.0+build-7.zip":             "v1.0.0+build-7.zip",
		"my file (1).zip":                "my.file..1..zip",
		"a/b:c":                          "a.b.c",
		"naïve.txt":                      "na.ve.txt",
	}
	for in, want := range tests {
		if got := AssetName(in); got != want {
			t.Errorf("AssetName(%q) = %q, want %q", in, got, want)
		}
	}
}
