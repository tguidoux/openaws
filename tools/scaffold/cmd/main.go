// Command scaffold generates a new openaws service from templates.
//
//	bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "..." [--ports api,ui,metrics]
//	bazel run //tools/scaffold -- new dummy --dry-run          # print the files it would create
//	bazel run //tools/scaffold -- new dummy --out /tmp/copy    # generate into a copy of the repo
//
// It creates every artifact a service needs (server, domain package stub,
// Helm chart, docs, examples) and registers the service in services.yaml, the
// root BUILD.bazel service_files filegroup, the openaws umbrella chart,
// deploy/helm/test.sh and the README services table.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/tguidoux/openaws/tools/scaffold"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "new":
		err = runNew(os.Args[2:])
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "❌", err)
		os.Exit(1)
	}
}

// runNew parses the flags of `scaffold new` and runs the generator.
func runNew(args []string) error {
	opts := scaffold.NewOpts{}
	i := 0
	for i < len(args) {
		arg := args[i]
		rest := args[i+1:]
		switch {
		case arg == "--help" || arg == "-h":
			usage()
			os.Exit(0)
		case arg == "--dry-run":
			opts.DryRun = true
			i++
		case strings.HasPrefix(arg, "--"):
			if len(rest) < 1 {
				return fmt.Errorf("missing value for %s", arg)
			}
			switch strings.TrimPrefix(arg, "--") {
			case "title":
				opts.Title = rest[0]
			case "aws":
				opts.AWS = rest[0]
			case "ports":
				ports, err := scaffold.ParsePorts(rest[0])
				if err != nil {
					return fmt.Errorf("parsing --ports: %w", err)
				}
				opts.Ports = ports
			case "out":
				opts.OutDir = rest[0]
			default:
				return fmt.Errorf("unknown flag %s", arg)
			}
			i += 2
		default:
			if opts.Name != "" {
				return fmt.Errorf("unexpected argument %q (name already set to %q)", arg, opts.Name)
			}
			if err := scaffold.ValidateName(arg); err != nil {
				return err
			}
			opts.Name = arg
			i++
		}
	}

	if opts.Name == "" {
		return fmt.Errorf("missing service name: usage: scaffold new <name> --title ... --aws ...")
	}
	if opts.Title == "" {
		return fmt.Errorf("missing --title (e.g. \"OpenSQS\")")
	}
	if opts.AWS == "" {
		return fmt.Errorf("missing --aws (the AWS service it is compatible with)")
	}
	return scaffold.Run(opts)
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: scaffold new <name> [flags]

Create a new openaws service from templates.

arguments:
  <name>            service name, lowercase alphanumeric (e.g. "sqs", "dynamodb")

flags:
  --title string    human title of the service (e.g. "OpenSQS") [required]
  --aws string      AWS service it is compatible with (e.g. "Simple Queue Service") [required]
  --ports api,ui,metrics
                    comma-separated api,ui,metrics ports (default: next free triple)
  --out dir         generate into a copy of the repository rooted at dir (for testing)
  --dry-run         print every file it would create instead of writing them
  --help            show this help
`)
}
