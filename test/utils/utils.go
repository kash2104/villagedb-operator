package utils

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2" // nolint:revive,staticcheck
)

const (
	defaultKindBinary  = "kind"
	defaultKindCluster = "kind"
)

func Run(cmd *exec.Cmd) (string, error) {
	dir, err := GetProjectDir()
	if err != nil {
		return "", err
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO111MODULE=on")
	command := strings.Join(cmd.Args, " ")
	_, _ = fmt.Fprintf(GinkgoWriter, "running: %q\n", command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("%q failed with error %q: %w", command, string(output), err)
	}
	return string(output), nil
}

func LoadImageToKindClusterWithName(name string) error {
	cluster := defaultKindCluster
	if value, ok := os.LookupEnv("KIND_CLUSTER"); ok {
		cluster = value
	}
	kindBinary := defaultKindBinary
	if value, ok := os.LookupEnv("KIND"); ok {
		kindBinary = value
	}
	_, err := Run(exec.Command(kindBinary, "load", "docker-image", name, "--name", cluster))
	return err
}

func GetProjectDir() (string, error) {
	workingDirectory, err := os.Getwd()
	if err != nil {
		return workingDirectory, fmt.Errorf("failed to get current working directory: %w", err)
	}
	return strings.ReplaceAll(workingDirectory, "/test/e2e", ""), nil
}
