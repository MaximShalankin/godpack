package semver

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want Version
		fail bool
	}{
		{"0.1.0", Version{0, 1, 0, ""}, false},
		{"1.2.3", Version{1, 2, 3, ""}, false},
		{"v1.2.3", Version{1, 2, 3, ""}, false},
		{"1.2.3-alpha.1", Version{1, 2, 3, "alpha.1"}, false},
		{"1.2.3+build.42", Version{1, 2, 3, ""}, false},
		{"1.2.3-rc.1+build.42", Version{1, 2, 3, "rc.1"}, false},
		{"", Version{}, true},
		{"1.2", Version{}, true},
		{"1.2.3.4", Version{}, true},
		{"a.b.c", Version{}, true},
		{"1.-2.3", Version{}, true},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if c.fail {
			if err == nil {
				t.Errorf("Parse(%q) ожидалась ошибка", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q) ошибка: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.0.0", "1.0.1", -1},
		{"1.1.0", "1.0.9", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.0.0-alpha", "1.0.0", -1}, // pre-release ниже релиза
		{"1.0.0", "1.0.0-alpha", 1},  // релиз выше pre-release
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.2", -1},
		{"1.0.0-rc.1", "1.0.0-alpha.1", 1}, // "rc" > "alpha" лексически
		{"1.0.0-1", "1.0.0-2", -1},         // числа по значению
		{"1.0.0-2", "1.0.0-10", -1},        // числа: 2 < 10 (не лексически)
		{"1.0.0-a", "1.0.0-1", 1},          // строка > числа (semver §11.4.4)
	}
	for _, c := range cases {
		a, _ := Parse(c.a)
		b, _ := Parse(c.b)
		got := Compare(a, b)
		if got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestString(t *testing.T) {
	v, _ := Parse("v1.2.3-rc.1+build.42")
	if got := v.String(); got != "1.2.3-rc.1" {
		t.Errorf("String() = %q, want 1.2.3-rc.1", got)
	}
}

func TestCheckMin(t *testing.T) {
	cases := []struct {
		actual, min string
		ok          bool
	}{
		{"1.0.0", "", true},            // пусто — нет проверки
		{"1.0.0", "1.0.0", true},       // равны — ок
		{"1.1.0", "1.0.0", true},       // выше
		{"0.9.0", "1.0.0", false},      // ниже
		{"1.0.0", "1.0.1", false},      // ниже по patch
		{"1.0.0-rc.1", "1.0.0", false}, // pre-release ниже релиза
		{"1.0.0", "1.0.0-rc.1", true},  // релиз выше pre-release
	}
	for _, c := range cases {
		err := CheckMin(c.actual, c.min)
		if (err == nil) != c.ok {
			t.Errorf("CheckMin(%q, %q): err=%v, want ok=%v", c.actual, c.min, err, c.ok)
		}
	}
	// невалидные строки — ошибки с понятным сообщением
	if err := CheckMin("not-a-version", "1.0.0"); err == nil {
		t.Error("CheckMin(not-a-version) expected error")
	}
	if err := CheckMin("1.0.0", "garbage"); err == nil {
		t.Error("CheckMin(garbage min) expected error")
	}
}

func TestIsValid(t *testing.T) {
	if !IsValid("1.0.0") {
		t.Error("1.0.0 должен быть валиден")
	}
	if IsValid("1.0") {
		t.Error("1.0 не должен быть валиден")
	}
}
