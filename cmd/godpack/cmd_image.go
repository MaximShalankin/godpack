package main

// cmd_image.go — `godpack image build`: обёртка над
// docker build с pinned CLAUDE_CLI_VERSION. Образ НЕ пересобирается на
// каждый коммит: godpack-код монтируется в контейнер отдельно
// (godpack-linux-<arch>, build-hash handshake), образ несёт только
// агент-CLI и утилиты.

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/MaximShalankin/godpack/internal/container"
)

// dockerBuildFn — seam для тестов.
var dockerBuildFn = func(args []string) error {
	cmd := exec.Command("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// buildImageArgs — argv для docker build (чистая функция, тестируется).
func buildImageArgs(dockerfile, tag, claudeVersion, goVersion string, noCache bool) []string {
	args := []string{"build", "-f", dockerfile, "-t", tag,
		"--build-arg", "CLAUDE_CLI_VERSION=" + claudeVersion,
		"--build-arg", "GO_VERSION=" + goVersion}
	if noCache {
		args = append(args, "--no-cache")
	}
	// Контекст — каталог Dockerfile: образ ничего не COPY'ит из репо.
	return append(args, filepath.Dir(dockerfile))
}

func cmdImage(args []string) {
	if len(args) == 0 || (args[0] != "build" && args[0] != "build-egress") {
		fmt.Fprintln(os.Stderr, "usage: godpack image build [--tag T] [--dockerfile P] [--claude-version V] [--go-version V] [--no-cache]")
		fmt.Fprintln(os.Stderr, "       godpack image build-egress [--tag T] [--squid-tag V] [--no-cache]")
		os.Exit(1)
	}
	if args[0] == "build-egress" {
		cmdImageBuildEgress(args[1:])
		return
	}
	fs := flag.NewFlagSet("image build", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dockerfile := fs.String("dockerfile", filepath.Join("images", "agent", "Dockerfile"), "путь к Dockerfile")
	tag := fs.String("tag", container.DefaultImage, "тег образа")
	claudeVersion := fs.String("claude-version", container.ClaudeCLIVersion, "версия @anthropic-ai/claude-code (pinned)")
	goVersion := fs.String("go-version", container.GoVersion, "версия Go toolchain (pinned)")
	noCache := fs.Bool("no-cache", false, "сборка без кэша")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}
	argv := buildImageArgs(*dockerfile, *tag, *claudeVersion, *goVersion, *noCache)
	if err := dockerBuildFn(argv); err != nil {
		fmt.Fprintf(os.Stderr, "Error: docker build: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ image built: %s (claude %s, go %s)\n", *tag, *claudeVersion, *goVersion)
}

// cmdImageBuildEgress — `godpack image build-egress`:
// образ egress-прокси (squid) поверх пиннутого ubuntu/squid.
func cmdImageBuildEgress(args []string) {
	fs := flag.NewFlagSet("image build-egress", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dockerfile := fs.String("dockerfile", filepath.Join("images", "egress", "Dockerfile"), "путь к Dockerfile")
	tag := fs.String("tag", container.DefaultEgressImage, "тег образа")
	squidTag := fs.String("squid-tag", container.EgressSquidTag, "тег ubuntu/squid (pinned)")
	noCache := fs.Bool("no-cache", false, "сборка без кэша")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	argv := buildEgressImageArgs(*dockerfile, *tag, *squidTag, *noCache)
	if err := dockerBuildFn(argv); err != nil {
		fmt.Fprintf(os.Stderr, "Error: docker build: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ image built: %s (squid %s)\n", *tag, *squidTag)
}

// buildEgressImageArgs — argv для docker build egress-образа (чистая
// функция, тестируется).
func buildEgressImageArgs(dockerfile, tag, squidTag string, noCache bool) []string {
	args := []string{"build", "-f", dockerfile, "-t", tag,
		"--build-arg", "SQUID_TAG=" + squidTag}
	if noCache {
		args = append(args, "--no-cache")
	}
	// Контекст — каталог Dockerfile: оттуда COPY'ится только squid.conf.
	return append(args, filepath.Dir(dockerfile))
}
