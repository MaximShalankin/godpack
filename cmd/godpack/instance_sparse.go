package main

// instance_sparse.go — light-sparse для open-режима (
// порция 2): чекаутится весь harness/content, кроме заведомо тяжёлых
// каталогов и tracked-файлов больше порога. Зоны в open больше не
// определяют sparse; `--read`/`--zone` лишь добавляют пути обратно,
// `--full` отключает sparse целиком.

import (
	"sort"
	"strconv"
	"strings"

	"github.com/MaximShalankin/godpack/internal/instances"
)

const defaultHeavyMaxMB = 10

// defaultHeavyExcludes — общее правило, не проектная специфика. Веса
// достаточно, чтобы не тащить в каждый worktree медиа/кэши/зависимости;
// конкретный проект может добавить свои пути через
// `instance.heavy_exclude` в ~/.godpack.json.
var defaultHeavyExcludes = []string{
	"**/video_maps/",
	"**/deliverables/",
	"**/node_modules/",
	"**/.venv/",
	"**/venv/",
	"**/__pycache__/",
	"**/.cache/",
	"**/.pytest_cache/",
	"**/.mypy_cache/",
	"/projects/*/video/out/",
	"/projects/*/video/build/",
}

// lightSparsePatterns возвращает non-cone sparse-паттерны: `/*` включает
// всё, затем negations выкидывают тяжёлое, затем write/read-пути
// возвращаются положительными паттернами (последнее совпадение выигрывает).
func lightSparsePatterns(root, ref string, zones instances.Zones, ic *InstanceConfig) []string {
	patterns := []string{"/*"}
	seen := map[string]bool{"/*": true}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		patterns = append(patterns, p)
	}

	for _, p := range defaultHeavyExcludes {
		add("!" + p)
	}
	threshold := int64(defaultHeavyMaxMB) << 20
	var extra []string
	if ic != nil {
		if ic.HeavyMaxMB > 0 {
			threshold = int64(ic.HeavyMaxMB) << 20
		} else if ic.HeavyMaxMB < 0 {
			threshold = 0
		}
		extra = ic.HeavyExclude
	}
	for _, p := range extra {
		p = strings.TrimSpace(strings.TrimPrefix(p, "/"))
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "!") {
			add(p)
			continue
		}
		add("!/" + p)
	}

	if threshold > 0 {
		for _, p := range heavyTrackedFiles(root, ref, threshold) {
			add("!/" + escapeSparsePath(p))
		}
	}

	// `--read`/`--zone` в open — явное «верни этот путь в checkout».
	for _, p := range append(append([]string{}, zones.Write...), zones.Read...) {
		n, err := instances.NormalizeZone(p)
		if err != nil || n == "" {
			continue
		}
		add("/" + escapeSparsePath(n))
	}

	// Local-state не чекаутится даже при --read: изоляция важнее.
	for _, p := range instances.DefaultLocalPaths {
		add("!/" + escapeSparsePath(strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")))
	}
	return patterns
}

// heavyTrackedFiles — tracked blobs в ref больше threshold байт.
func heavyTrackedFiles(root, ref string, threshold int64) []string {
	out, err := gitOutput(root, "ls-tree", "-r", "-l", "-z", ref)
	if err != nil {
		return nil
	}
	var heavy []string
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		tab := strings.IndexByte(entry, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(entry[:tab])
		// mode type sha size
		if len(meta) < 4 || meta[1] != "blob" {
			continue
		}
		size, err := strconv.ParseInt(meta[3], 10, 64)
		if err != nil || size <= threshold {
			continue
		}
		heavy = append(heavy, entry[tab+1:])
	}
	sort.Strings(heavy)
	return heavy
}

// escapeSparsePath экранирует glob-спецсимволы, чтобы точный путь большого
// файла не превратился в паттерн.
func escapeSparsePath(p string) string {
	var b strings.Builder
	for i, r := range p {
		if strings.ContainsRune(`\*?[]`, r) {
			b.WriteByte('\\')
		}
		if i == 0 && (r == '!' || r == '#') {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	if strings.HasSuffix(p, " ") {
		// gitignore-style: хвостовой пробел значим только с экраном.
		return strings.TrimSuffix(b.String(), " ") + `\ `
	}
	return b.String()
}
