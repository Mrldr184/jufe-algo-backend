package studentid

import "testing"

func TestNormalize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "7 digit", in: "0256853", want: "2202506853"},
		{name: "7 digit other year", in: "0246853", want: "2202406853"},
		{name: "10 digit", in: "2202506853", want: "2202506853"},
		{name: "trim spaces", in: "  0256853 ", want: "2202506853"},
		{name: "full-width space wrap", in: "　0256853　", want: "2202506853"},
		{name: "excel apostrophe", in: "'0256853", want: "2202506853"},
		{name: "full-width digits", in: "０２５６８５３", want: "2202506853"},
		{name: "empty", in: "", wantErr: true},
		{name: "letters", in: "02568a3", wantErr: true},
		{name: "length 6", in: "025685", wantErr: true},
		{name: "length 8", in: "02568531", wantErr: true},
		{name: "length 9", in: "220250685", wantErr: true},
		{name: "length 11", in: "22025068531", wantErr: true},
		{name: "7 digit not starting 0", in: "1256853", wantErr: true},
		{name: "10 digit wrong prefix", in: "2302506853", wantErr: true},
		{name: "10 digit year tens non-zero", in: "2212506853", wantErr: true},
		{name: "10 digit separator non-zero", in: "2202516853", wantErr: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Normalize(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Normalize(%q) = %q, want error", tc.in, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("Normalize(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestStudentID7(t *testing.T) {
	t.Parallel()
	got, err := StudentID7("2202506853")
	if err != nil || got != "0256853" {
		t.Fatalf("StudentID7 = %q, %v; want 0256853", got, err)
	}
	if _, err := StudentID7("0256853"); err != nil {
		t.Fatalf("StudentID7 should normalize 7-digit input: %v", err)
	}
	if _, err := StudentID7("2302506853"); err == nil {
		t.Fatal("StudentID7 accepted invalid canonical id")
	}
}

func TestValidateCanonical(t *testing.T) {
	t.Parallel()
	if err := ValidateCanonical("2202506853"); err != nil {
		t.Fatalf("valid id rejected: %v", err)
	}
	for _, bad := range []string{"220250853", "2302506853", "2202516853", "220250685a", "0256853"} {
		if er := ValidateCanonical(bad); er == nil {
			t.Fatalf("ValidateCanonical(%q) accepted", bad)
		}
	}
}
