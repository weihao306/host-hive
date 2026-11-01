//go:build linux

package system

import "testing"

func TestParseCPUInfo(t *testing.T) {
	cases := []struct {
		name     string
		data     string
		wantMode string
		wantMHz  float64
	}{
		{
			name:     "intel model name with frequency",
			data:     "processor\t: 0\nvendor_id\t: GenuineIntel\nmodel name\t: Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz\ncpu MHz\t\t: 800.021\nflags\t: fpu vme\n",
			wantMode: "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz",
			wantMHz:  800.021,
		},
		{
			name:     "amd model name without frequency",
			data:     "processor\t: 0\nmodel name\t: AMD Ryzen 5 7430U with Radeon Graphics\ncpu MHz\t\t: 1110.828\n",
			wantMode: "AMD Ryzen 5 7430U with Radeon Graphics",
			wantMHz:  1110.828,
		},
		{
			name:     "max cpu MHz across processors",
			data:     "processor\t: 0\ncpu MHz\t\t: 1110.828\nprocessor\t: 1\ncpu MHz\t\t: 4249.383\nprocessor\t: 2\ncpu MHz\t\t: 1396.516\n",
			wantMode: "",
			wantMHz:  4249.383,
		},
		{
			name:     "numeric model field is not matched",
			data:     "processor\t: 0\nmodel\t: 158\nmodel name\t: Intel(R) Core(TM) i9 CPU @ 3.10GHz\ncpu MHz\t\t: 3100.000\n",
			wantMode: "Intel(R) Core(TM) i9 CPU @ 3.10GHz",
			wantMHz:  3100.000,
		},
		{
			name:     "missing model name and cpu MHz returns zero values",
			data:     "processor\t: 0\nBogoMIPS\t: 108.00\nFeatures\t: fp asimd\n",
			wantMode: "",
			wantMHz:  0,
		},
		{
			name:     "empty input",
			data:     "",
			wantMode: "",
			wantMHz:  0,
		},
	}

	for _, tc := range cases {
		gotModel, gotMHz := parseCPUInfo([]byte(tc.data))
		if gotModel != tc.wantMode || gotMHz != tc.wantMHz {
			t.Errorf("%s: parseCPUInfo() = (%q, %v), want (%q, %v)", tc.name, gotModel, gotMHz, tc.wantMode, tc.wantMHz)
		}
	}
}

func TestParseModelMHz(t *testing.T) {
	cases := []struct {
		name    string
		model   string
		wantMHz float64
	}{
		{name: "intel base frequency", model: "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz", wantMHz: 3000},
		{name: "integer gigahertz", model: "Intel(R) Xeon(R) CPU X5650 @ 2.67GHz", wantMHz: 2670},
		{name: "case insensitive", model: "Some CPU @ 2.10ghz", wantMHz: 2100},
		{name: "amd has no frequency", model: "AMD Ryzen 5 7430U with Radeon Graphics", wantMHz: 0},
		{name: "empty model", model: "", wantMHz: 0},
	}

	for _, tc := range cases {
		if got := parseModelMHz(tc.model); got != tc.wantMHz {
			t.Errorf("%s: parseModelMHz(%q) = %v, want %v", tc.name, tc.model, got, tc.wantMHz)
		}
	}
}
