package agentroom

import (
	"maps"
	"slices"
	"strings"
)

const indexDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// The wire revisions remain unchanged. Reprojecting the ordered view from
// those revisions keeps successive merges independent of packet arrival order.
func repairDuplicateIndices(ordered []Element) []Element {
	if len(ordered) < 2 {
		return ordered
	}
	indices := make([]string, len(ordered))
	duplicates := make(map[string]bool)
	for i, e := range ordered {
		indices[i] = field[string](e, "index")
		if !validLegacyIndex(indices[i]) {
			return ordered
		}
		if i > 0 && indices[i-1] == indices[i] {
			duplicates[indices[i]] = true
		}
	}
	if len(duplicates) == 0 {
		return ordered
	}
	repaired := slices.Clone(ordered)
	for start := 0; start < len(indices); {
		if !duplicates[indices[start]] {
			start++
			continue
		}
		end := start + 1
		for end < len(indices) && duplicates[indices[end]] {
			end++
		}
		var lower, upper string
		if start > 0 {
			lower = indices[start-1]
		}
		if end < len(indices) {
			upper = indices[end]
		}
		keys := make([]string, end-start)
		if !fillNativeIndices(keys, lower, upper) {
			return ordered
		}
		for i, key := range keys {
			if indices[start+i] != key {
				repaired[start+i] = maps.Clone(ordered[start+i])
				repaired[start+i].set("index", key)
			}
		}
		start = end
	}
	return repaired
}

func fillNativeIndices(keys []string, lower, upper string) bool {
	if len(keys) == 0 {
		return true
	}
	if upper == "" {
		for i := range keys {
			lower = nextIndex(lower)
			if !validLegacyIndex(lower) {
				return false
			}
			keys[i] = lower
		}
		return true
	}
	if lower == "" {
		for i := len(keys) - 1; i >= 0; i-- {
			key := indexBefore(upper)
			if !validLegacyIndex(key) || key >= upper {
				return false
			}
			keys[i], upper = key, key
		}
		return true
	}
	middle := len(keys) / 2
	a, b := indexInteger(lower), indexInteger(upper)
	key := nextIndex(a)
	switch {
	case a == b:
		key = a + indexMidpoint(lower[len(a):], upper[len(b):])
	case key >= upper:
		key = a + indexMidpoint(lower[len(a):], "")
	}
	if !validLegacyIndex(key) || key <= lower || key >= upper {
		return false
	}
	keys[middle] = key
	return fillNativeIndices(keys[:middle], lower, key) && fillNativeIndices(keys[middle+1:], key, upper)
}

func indexInteger(index string) string {
	head := index[0]
	if head < 'a' {
		return index[:int('Z'-head)+2]
	}
	return index[:int(head-'a')+2]
}

func indexBefore(index string) string {
	prefix := indexInteger(index)
	if prefix < index && validLegacyIndex(prefix) {
		return prefix
	}
	digits := []byte(prefix)
	for i := len(digits) - 1; i > 0; i-- {
		digit := strings.IndexByte(indexDigits, digits[i])
		if digit > 0 {
			digits[i] = indexDigits[digit-1]
			candidate := string(digits)
			if validLegacyIndex(candidate) {
				return candidate
			}
			return candidate + "V"
		}
		digits[i] = 'z'
	}
	head := prefix[0]
	switch {
	case head == 'a':
		return "Zz"
	case head > 'a':
		return string(head-1) + strings.Repeat("z", len(prefix)-2)
	case head > 'A':
		return string(head-1) + strings.Repeat("z", len(prefix))
	default:
		return prefix + indexMidpoint("", index[len(prefix):])
	}
}

func indexMidpoint(lower, upper string) string {
	for i := 0; i < len(upper); i++ {
		digit := byte('0')
		if i < len(lower) {
			digit = lower[i]
		}
		if digit != upper[i] {
			if i > 0 {
				return upper[:i] + indexMidpoint(lower[min(i, len(lower)):], upper[i:])
			}
			break
		}
	}
	lo, hi := 0, len(indexDigits)
	if lower != "" {
		lo = strings.IndexByte(indexDigits, lower[0])
	}
	if upper != "" {
		hi = strings.IndexByte(indexDigits, upper[0])
	}
	if hi-lo > 1 {
		return string(indexDigits[(lo+hi+1)/2])
	}
	if len(upper) > 1 {
		return upper[:1]
	}
	return string(indexDigits[lo]) + indexMidpoint(lower[min(1, len(lower)):], "")
}
