package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func exportLocal(ctx context.Context, source, format, output string, preview bool) int {
	if output == "" || (format != "excalidraw" && format != "png" && format != "svg") {
		return writeLocalError(os.Stderr, "Provide --output and use the excalidraw, png, or svg format.")
	}
	input, err := readCommandJSON[json.RawMessage](ctx, source)
	if ctx.Err() != nil {
		return writeLocalError(os.Stderr, "Drawing input was cancelled.")
	}
	if err != nil {
		return writeResponse(os.Stdout, response{Code: "INVALID_DRAWING"})
	}
	return saveDrawing(input, format, output, preview)
}

func saveDrawing(source json.RawMessage, format, output string, preview bool) int {
	if format != "excalidraw" && format != "png" && format != "svg" {
		return writeResponse(os.Stdout, response{Code: "INVALID_FORMAT"})
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) || !exportDirectoryExists(output) {
		return writeLocalError(os.Stderr, "Choose a new output file in an existing directory.")
	}
	var drawing agentroom.SeedDrawing
	if json.Unmarshal(source, &drawing) != nil || drawing.Elements == nil {
		return writeResponse(os.Stdout, response{Code: "INVALID_DRAWING"})
	}
	if err := agentroom.CheckDrawingFiles(drawing); err != nil {
		return writeResponse(os.Stdout, responseError(err))
	}
	bytes := []byte(source)
	var metadata agentroom.ImageResult
	if format != "excalidraw" {
		var err error
		bytes, metadata, err = agentroom.Render(drawing, format)
		if err != nil {
			return writeResponse(os.Stdout, responseError(err))
		}
	}
	if !preview {
		if err := privateWrite(output, bytes); err != nil {
			return writeLocalError(os.Stderr, "Cannot write the drawing. Choose a new output file.")
		}
	}
	return writeResponse(os.Stdout, response{Code: "OK", Data: map[string]any{"format": format, "bytes": len(bytes), "render": metadata, "preview": preview}})
}

func exportDirectoryExists(output string) bool {
	info, err := os.Stat(filepath.Dir(output))
	return err == nil && info.IsDir()
}

func storageSnapshot(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("storage-snapshot", flag.ContinueOnError)
	base := flags.String("storage-url", "", "Self-hosted HTTP storage API base")
	source := flags.String("invite", "", "Private invitation file or stdin")
	commandHelp(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *source == "" || *base == "" {
		return writeLocalError(os.Stderr, "Provide --storage-url and --invite to read the stored scene.")
	}
	raw, err := readInvite(ctx, *source)
	if err != nil {
		if ctx.Err() != nil {
			return writeLocalError(os.Stderr, "Invitation input was cancelled.")
		}
		return writeLocalError(os.Stderr, "Read the invitation from stdin or an owner-only regular file.")
	}
	invite, err := agentroom.ParseInvite(raw)
	if err != nil {
		return writeResponse(os.Stdout, responseError(err))
	}
	storage, err := agentroom.NewHTTPStorage(*base)
	if err != nil {
		return writeResponse(os.Stdout, responseError(err))
	}
	elements, err := storage.ReadStoredScene(ctx, invite)
	if err != nil {
		return writeResponse(os.Stdout, responseError(err))
	}
	return writeResponse(os.Stdout, response{Code: "OK", Data: map[string]any{"source": "http_storage", "scope": "storage_snapshot", "online_write_ready": false, "elements": elements}})
}
