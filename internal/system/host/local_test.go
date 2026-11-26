//go:build linux

package host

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

func TestParseCPUTicksLinuxAccounting(t *testing.T) {
	total, idle, ok := parseCPUTicks("cpu 100 20 30 400 50 60 70 80 90 10\n")
	if !ok || total != 810 || idle != 450 {
		t.Fatalf("total=%d idle=%d ok=%v; want 810, 450, true", total, idle, ok)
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

func TestParseCPUTicks(t *testing.T) {
	cases := []struct {
		name      string
		data      string
		wantTotal uint64
		wantIdle  uint64
		wantOk    bool
	}{
		{
			name:      "aggregate cpu line with wait fields",
			data:      "cpu  100 20 30 400 5 6 7\ncpu0 10 2 3 40 0 0 0\ncpu1 90 18 27 360 5 6 7\npids 1234\n",
			wantTotal: 568,
			wantIdle:  405,
			wantOk:    true,
		},
		{
			name:      "legacy four-field aggregate line",
			data:      "cpu  100 20 30 400\ncpu0 100 20 30 400\n",
			wantTotal: 550,
			wantIdle:  400,
			wantOk:    true,
		},
		{
			name:      "steal field counts total not idle",
			data:      "cpu  100 20 30 400 5 6 7 40\ncpu0 1 2 3 4\n",
			wantTotal: 608,
			wantIdle:  405,
			wantOk:    true,
		},
		{
			name:      "core lines without aggregate line not matched",
			data:      "cpu0 1 2 3 4\ncpu1 5 6 7 8\npids 42\n",
			wantTotal: 0,
			wantIdle:  0,
			wantOk:    false,
		},
		{
			name:      "non-numeric field invalid",
			data:      "cpu  100 x 30 400\n",
			wantTotal: 0,
			wantIdle:  0,
			wantOk:    false,
		},
		{
			name:      "aggregate line without values invalid",
			data:      "cpu\npids 1\n",
			wantTotal: 0,
			wantIdle:  0,
			wantOk:    false,
		},
		{
			name:      "empty input",
			data:      "",
			wantTotal: 0,
			wantIdle:  0,
			wantOk:    false,
		},
	}

	for _, tc := range cases {
		total, idle, ok := parseCPUTicks(tc.data)
		if ok != tc.wantOk || (!tc.wantOk && (total != 0 || idle != 0)) || (tc.wantOk && (total != tc.wantTotal || idle != tc.wantIdle)) {
			t.Errorf("%s: parseCPUTicks() = (%d, %d, %v), want (%d, %d, %v)", tc.name, total, idle, ok, tc.wantTotal, tc.wantIdle, tc.wantOk)
		}
	}
}
