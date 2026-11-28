// Command check verifies that the repository follows the openaws service
// conventions for every service in services.yaml, and can list services.
//
//	bazel run //tools/services:check            # verify conventions
//	bazel run //tools/services:check -- list    # print service names (one per line)
//	bazel run //tools/services:check -- matrix  # print a JSON array for CI matrices
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tguidoux/openaws/tools/services"
)

func repoRoot() string {
	if wd := os.Getenv("BUILD_WORKSPACE_DIRECTORY"); wd != "" {
		return wd
	}
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot find repository root:", err)
		os.Exit(2)
	}
	return strings.TrimSpace(string(out))
}

func main() {
	root := repoRoot()
	reg, err := services.Load(filepath.Join(root, services.RegistryFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "❌", err)
		os.Exit(1)
	}

	cmd := "check"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "list":
		fmt.Println(strings.Join(reg.Names(), "\n"))
	case "matrix":
		b, _ := json.Marshal(reg.Names())
		fmt.Println(string(b))
	case "check":
		problems := services.Check(root, reg, services.RegistryFile)
		if len(problems) > 0 {
			for _, p := range problems {
				fmt.Fprintln(os.Stderr, "❌", p)
			}
			os.Exit(1)
		}
		fmt.Printf("✅ %d services follow the openaws conventions: %s\n", len(reg.Services), strings.Join(reg.Names(), ", "))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (use check, list or matrix)\n", cmd)
		os.Exit(2)
	}
}
