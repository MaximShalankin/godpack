// Package semver — минимальный семвер без внешних зависимостей
// . Поддерживает major.minor.patch с опциональным
// prerelease (-alpha.1, -rc.2) и build metadata (+build.123, игнорируется
// при сравнении — semver §10).
//
// Область применения в P1: `min_core_version` в манифестах аддонов и
// рецептах — проверка `current >= min` при install/start. Полноценный
// semver-2.0.0 (диапазоны, pre-release приоритеты по §11) не нужен:
// владельцу достаточно линейного сравнения.
package semver

import (
	"fmt"
	"strconv"
	"strings"
)

// Version — разобранный семвер.
type Version struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string // без ведущего "-"
}

// Parse разбирает "MAJOR.MINOR.PATCH[-prerelease][+build]".
// Leading "v" допускается (git-теги). Пустая/битая строка — ошибка.
func Parse(s string) (Version, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Version{}, fmt.Errorf("semver: пустая строка")
	}
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	// build metadata — отбрасываем (semver §10).
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
	}
	pre := ""
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		pre = s[dash+1:]
		s = s[:dash]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("semver: ожидалось MAJOR.MINOR.PATCH, получено %q", s)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Version{}, fmt.Errorf("semver: компонент %q не натуральное число", p)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Prerelease: pre}, nil
}

// String — каноническое представление (без build, с prerelease).
func (v Version) String() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		return base + "-" + v.Prerelease
	}
	return base
}

// Compare возвращает -1 / 0 / +1. Prerelease ниже релиза того же
// major.minor.patch (semver §11.3): 1.0.0-alpha < 1.0.0.
func Compare(a, b Version) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	return cmpPrerelease(a.Prerelease, b.Prerelease)
}

// cmpPrerelease: оба пустые = равны; пустой > непустого (релиз выше
// pre-release); оба непустые — лексикографически по dot-сегментам
// (числовые сегменты сравниваются численно, как в semver §11.4).
func cmpPrerelease(a, b string) int {
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return 1 // релиз выше pre-release
	case b == "":
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aErr := strconv.Atoi(as[i])
		bi, bErr := strconv.Atoi(bs[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpInt(ai, bi)
			}
		case aErr == nil:
			return -1 // число < строки (semver §11.4.4)
		case bErr == nil:
			return 1
		default:
			if as[i] != bs[i] {
				if as[i] < bs[i] {
					return -1
				}
				return 1
			}
		}
	}
	return cmpInt(len(as), len(bs))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// CheckMin — проверка "actual >= min". Возвращает nil при успехе или
// понятную ошибку для сообщения пользователю (компонент сравнения уже
// разобран; оба аргумента — сырые строки, парсер внутри).
func CheckMin(actual, min string) error {
	if min == "" {
		return nil // поле не задано — проверки нет
	}
	a, err := Parse(actual)
	if err != nil {
		return fmt.Errorf("semver: не удалось разобрать текущую версию %q: %v", actual, err)
	}
	m, err := Parse(min)
	if err != nil {
		return fmt.Errorf("semver: не удалось разобрать min_core_version %q: %v", min, err)
	}
	if Compare(a, m) < 0 {
		return fmt.Errorf("требуется core ≥%s, текущий %s", m.String(), a.String())
	}
	return nil
}

// IsValid — быстрый валидатор (для сообщений "битый манифест").
func IsValid(s string) bool {
	_, err := Parse(s)
	return err == nil
}
