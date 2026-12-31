package agentroom

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type NativeRemap struct {
	Elements map[string]string `json:"elements,omitempty"`
	Groups   map[string]string `json:"groups,omitempty"`
	Files    map[string]string `json:"files,omitempty"`
}

type NativeImport struct {
	Operation string          `json:"operation_id"`
	Drawing   json.RawMessage `json:"drawing"`
}

func (request NativeImport) Draft(snapshot Snapshot, room string) (Draft, error) {
	draft := Draft{Operation: request.Operation, native: true, Depends: make(map[string]string), files: make(map[string]Element)}
	var drawing SeedDrawing
	if json.Unmarshal(request.Drawing, &drawing) != nil {
		return draft, failure("INVALID_IMPORT")
	}
	if !operationPattern.MatchString(request.Operation) || len(drawing.Elements) == 0 || len(drawing.Elements) > 128 {
		return draft, failure("INVALID_IMPORT")
	}
	editor := newNativeEditor(snapshot, &draft)
	source := make(map[string]Element)
	all := make(map[string]string)
	reserved := make(map[string]bool)
	for _, record := range drawing.Elements {
		key := id(record)
		if key == "" || strings.ContainsRune(key, 0) || source[key] != nil || !knownNativeType(field[string](record, "type")) {
			return draft, failure("INVALID_IMPORT")
		}
		source[key] = record
		all[key] = ""
		reserved[key] = true
	}
	if err := validateNativeScope(source, all); err != nil {
		return draft, err
	}
	refs, err := imageReferences(drawing.Elements)
	if err != nil {
		return draft, err
	}
	if len(refs) > maxSeedFiles {
		return draft, failure("LIMIT_EXCEEDED")
	}
	fileIDs := make(map[string]string, len(refs))
	for _, key := range slices.Sorted(maps.Keys(refs)) {
		file, err := parseImageFile(drawing.Files[key], key)
		if err != nil {
			return draft, err
		}
		newID := nativeAssetID(room, request.Operation, key)
		record := maps.Clone(file.record)
		record.set("id", newID)
		draft.files[newID] = record
		fileIDs[key] = newID
	}
	ids, groups := make(map[string]string), make(map[string]string)
	usedGroups := make(map[string]bool)
	for _, e := range snapshot.Elements {
		for _, group := range groupIDs(e) {
			usedGroups[group] = true
		}
	}
	for _, e := range drawing.Elements {
		key := id(e)
		next := key
		if editor.before[key] != nil {
			next = intentNativeID(room, request.Operation, "import/"+key)
			if editor.before[next] != nil || reserved[next] {
				return draft, failure("CONFLICT")
			}
			reserved[next] = true
		}
		ids[key] = next
		for _, group := range groupIDs(e) {
			if _, ok := groups[group]; ok {
				continue
			}
			nextGroup := group
			if usedGroups[group] {
				nextGroup = intentNativeID(room, request.Operation, "import-group/"+group)
				if usedGroups[nextGroup] {
					return draft, failure("CONFLICT")
				}
			}
			groups[group] = nextGroup
		}
	}
	for _, e := range drawing.Elements {
		record := maps.Clone(e)
		record.set("id", ids[id(e)])
		if err := mapRefs(record, ids, true); err != nil {
			return draft, err
		}
		if ids := groupIDs(record); len(ids) > 0 {
			for i, group := range ids {
				ids[i] = groups[group]
			}
			record.set("groupIds", ids)
		}
		if key := field[string](record, "fileId"); key != "" {
			newID := nativeAssetID(room, request.Operation, key)
			if draft.files[newID] != nil {
				record.set("fileId", newID)
			} else if !liveElement(record) {
				record.set("fileId", nil)
			}
		}
		if liveElement(record) && field[string](record, "type") == "image" {
			record.set("status", "saved")
		}
		if err := editor.add(record); err != nil {
			return draft, err
		}
	}
	draft.remapped = &NativeRemap{Elements: ids, Groups: groups, Files: fileIDs}
	err = editor.finish()
	return draft, err
}
