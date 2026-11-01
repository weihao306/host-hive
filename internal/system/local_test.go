//go:build linux

package system

import "testing"

func TestParseCPUModel(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "intel model name with frequency",
			data: "processor\t: 0\nvendor_id\t: GenuineIntel\nmodel name\t: Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz\nflags\t: fpu vme\n",
			want: "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz",
		},
		{
			name: "amd model name without frequency",
			data: "processor\t: 0\nmodel name\t: AMD Ryzen 5 7430U with Radeon Graphics\n",
			want: "AMD Ryzen 5 7430U with Radeon Graphics",
		},
		{
			name: "multiple processors use the first entry",
			data: "processor\t: 0\nmodel name\t: Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz\nprocessor\t: 1\nmodel name\t: Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz\n",
			want: "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz",
		},
		{
			name: "numeric model field is not matched",
			data: "processor\t: 0\nmodel\t: 158\nmodel name\t: Intel(R) Core(TM) i9 CPU @ 3.10GHz\n",
			want: "Intel(R) Core(TM) i9 CPU @ 3.10GHz",
		},
		{
			name: "missing model name returns empty",
			data: "processor\t: 0\nBogoMIPS\t: 108.00\nFeatures\t: fp asimd\n",
			want: "",
		},
		{
			name: "empty input",
			data: "",
			want: "",
		},
	}

	for _, tc := range cases {
		if got := parseCPUModel([]byte(tc.data)); got != tc.want {
			t.Errorf("%s: parseCPUModel() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
