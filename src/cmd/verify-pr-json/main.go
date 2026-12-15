package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/shell"
	difflib "github.com/paulhankin/diff"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx := context.Background()

	repoName := flag.String("repo-name", "registry", "Repository name where this script will run into")
	repoOwner := flag.String("repo-owner", "opentofu", "The owner of the repository")
	prNumber := flag.Int("pr-number", -1, "The number of the pull request to run this script against")
	flag.Parse()

	logger = logger.With("pr_number", *prNumber)

	token, err := github.EnvAuthToken()
	if err != nil {
		logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}
	ghClient := github.NewClient(ctx, logger, token)

	files, err := ghClient.PRChangedFiles(*repoOwner, *repoName, *prNumber)
	moduleFiles, providerFiles := groupFiles(logger, files)

	if len(moduleFiles) == 0 && len(providerFiles) == 0 {
		logger.Info("No provider or module JSON changes detected.")
		os.Exit(0)
	}
	var outputCollector bytes.Buffer
	processProviders(ctx, logger, ghClient, providerFiles, &outputCollector)
	processModules(ctx, logger, ghClient, moduleFiles, &outputCollector)
	if out := strings.TrimSpace(outputCollector.String()); out != "" {
		if err := ghClient.AddPullRequestComment(*repoOwner, *repoName, out, *prNumber); err != nil {
			logger.With("error", err).Error("Failed to add pull request comment")
		}
		os.Exit(1)
	}
	os.Exit(0)
}

func groupFiles(logger *slog.Logger, files []string) ([]string, []string) {
	var moduleFiles, providerFiles []string
	for _, file := range files {
		switch {
		case strings.HasPrefix(file, "modules/") && strings.HasSuffix(file, ".json"):
			moduleFiles = append(moduleFiles, file)
		case strings.HasPrefix(file, "providers/") && strings.HasSuffix(file, ".json"):
			providerFiles = append(providerFiles, file)
		default:
			logger.With("file", file).Warn("found unexpected file in a submission PR")
		}
	}
	return moduleFiles, providerFiles
}

func diff(ctx context.Context, original, generated string) (string, error) {
	originalJson, err := jq(ctx, original)
	if err != nil {
		return "", fmt.Errorf("jq on %q failed: %w", original, err)
	}
	generatedJson, err := jq(ctx, generated)
	if err != nil {
		return "", fmt.Errorf("jq on %q failed: %w", generated, err)
	}
	originalLines := strings.Split(originalJson, "\n")
	generatedLines := strings.Split(generatedJson, "\n")
	edit := difflib.NewDiffer().Diff(difflib.NewLineSequence(originalLines), difflib.NewLineSequence(generatedLines))
	var result strings.Builder
	i, j := 0, 0
	for _, e := range edit {
		for row := 0; row < e.DI|e.DJ; row++ {
			switch {
			case e.DI != 0 && e.DJ != 0:
				result.WriteString(" " + originalLines[i+row])
			case e.DI != 0:
				result.WriteString("-" + originalLines[i+row])
			case e.DJ != 0:
				result.WriteString("+" + generatedLines[j+row])
			}
			result.WriteString("\n")
		}
		i, j = i+e.DI, j+e.DJ
	}
	return result.String(), nil
}

func jq(ctx context.Context, inputFile string) (string, error) {
	args := []string{"--sort-keys", ". | del(.versions_errors[]?.utc_time) | del(.versions[]?.discovered)", inputFile}
	return shell.Run(ctx, "jq", args...)
}
