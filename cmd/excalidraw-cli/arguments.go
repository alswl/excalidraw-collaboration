package main

import (
	"flag"
	"fmt"
	"os"
)

func takesJSON(command string) bool {
	switch command {
	case "preview", "draw", "query", "intent", "commit", "readback", "verify", "asset", "edit", "undo", "import", "layout", "choose":
		return true
	default:
		return false
	}
}

func validateFlags(command string, flags *flag.FlagSet, online bool) string {
	var invalid string
	flags.Visit(func(f *flag.Flag) {
		if invalid != "" {
			return
		}
		if !flagApplies(command, f.Name, online) {
			invalid = fmt.Sprintf("Flag --%s does not apply to this invocation of %s.", f.Name, command)
		}
	})
	return invalid
}

func flagApplies(command, name string, online bool) bool {
	switch name {
	case "socket":
		return online
	case "input":
		return takesJSON(command) || command == "export" && !online
	case "after":
		return command == "watch"
	case "allow-last-copy":
		return command == "leave"
	case "format", "output", "preview":
		return command == "export"
	case "selector", "decision", "decision-preview", "host", "fallback-agent", "budget-ms", "decision-ms", "agent-ms":
		return command == "layout"
	default:
		return false
	}
}

func commandHelp(flags *flag.FlagSet) {
	flags.Usage = func() {
		out := flags.Output()
		_, _ = fmt.Fprintln(out, "Usage")
		command := flags.Name()
		switch command {
		case "serve":
			_, _ = fmt.Fprintln(out, "  excalidraw-cli serve --socket PATH --relay URL --invite FILE")
			_, _ = fmt.Fprintln(out, "  excalidraw-cli serve --socket PATH --relay URL --create --invite-out FILE")
		case "storage-snapshot":
			_, _ = fmt.Fprintln(out, "  excalidraw-cli storage-snapshot --storage-url API --invite FILE")
		case "export":
			_, _ = fmt.Fprintln(out, "  excalidraw-cli export --socket PATH [--output FILE] [--format FORMAT]")
			_, _ = fmt.Fprintln(out, "  excalidraw-cli export --input DRAWING --output FILE [--format FORMAT]")
		default:
			extra := ""
			if takesJSON(command) {
				extra = " --input FILE"
			}
			_, _ = fmt.Fprintf(out, "  excalidraw-cli %s --socket PATH%s\n", command, extra)
		}
		_, _ = fmt.Fprintln(out, "\nOptions")
		flags.VisitAll(func(f *flag.Flag) {
			if command == "serve" || command == "storage-snapshot" || flagApplies(command, f.Name, true) || flagApplies(command, f.Name, false) {
				_, _ = fmt.Fprintf(out, "  --%s  %s\n", f.Name, f.Usage)
			}
		})
	}
}

func argumentError(message string) int {
	_, _ = fmt.Fprintln(os.Stderr, message)
	return 2
}
