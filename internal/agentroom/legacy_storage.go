package agentroom

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	assetWireMax  = 4 << 20
	assetURLMax   = 3 << 20
	assetMetaMax  = 16 << 10
	assetPlainMax = assetURLMax + assetMetaMax + 12
	assetTimeout  = 5 * time.Second
)

// HTTPStorage uses the self-hosted browser file API. It receives only opaque
// IDs and encrypted file envelopes.
type HTTPStorage struct {
	base   string
	client *http.Client
}

func NewHTTPStorage(base string) (*HTTPStorage, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, failure("INVALID_STORAGE_URL")
	}
	trimmed := strings.TrimRight(u.Path, "/")
	if trimmed != "" && path.Clean(trimmed) != trimmed {
		return nil, failure("INVALID_STORAGE_URL")
	}
	u.Path = trimmed
	return &HTTPStorage{base: u.String(), client: &http.Client{
		Timeout:       assetTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type storedFile struct {
	record Element
	data   []byte
}

type AssetEvidence struct {
	ID       string   `json:"file_id"`
	ImageIDs []string `json:"image_ids"`
	MIME     string   `json:"mime_type"`
	Size     int      `json:"bytes"`
	Digest   string   `json:"sha256"`
}

func (file storedFile) evidence(imageIDs []string) AssetEvidence {
	sum := sha256.Sum256(file.data)
	return AssetEvidence{
		ID:       field[string](file.record, "id"),
		ImageIDs: imageIDs,
		MIME:     field[string](file.record, "mimeType"),
		Size:     len(file.data),
		Digest:   hex.EncodeToString(sum[:]),
	}
}

func parseImageFile(record Element, expectedID string) (storedFile, error) {
	if !roomPattern.MatchString(expectedID) || field[string](record, "id") != expectedID {
		return storedFile{}, failure("INVALID_FILE_REFERENCE")
	}
	mime := field[string](record, "mimeType")
	if mime != "image/png" && mime != "image/jpeg" {
		return storedFile{}, failure("UNSUPPORTED_IMAGE")
	}
	dataURL := field[string](record, "dataURL")
	if len(dataURL) > assetURLMax {
		return storedFile{}, failure("LIMIT_EXCEEDED")
	}
	encoded, ok := strings.CutPrefix(dataURL, "data:"+mime+";base64,")
	if !ok {
		return storedFile{}, failure("INVALID_IMAGE")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return storedFile{}, failure("INVALID_IMAGE")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || "image/"+format != mime {
		return storedFile{}, failure("INVALID_IMAGE")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 ||
		config.Width*config.Height > 8_000_000 {
		return storedFile{}, failure("LIMIT_EXCEEDED")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return storedFile{}, failure("INVALID_IMAGE")
	}
	return storedFile{record, data}, nil
}

func (s *HTTPStorage) request(ctx context.Context, method, collection, id string, payload []byte) (*http.Response, error) {
	if !roomPattern.MatchString(id) {
		return nil, failure("INVALID_FILE_REFERENCE")
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+"/"+collection+"/"+id, body)
	if err != nil {
		return nil, failure("INVALID_STORAGE_URL")
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache")
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.GetBody = nil
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, failure("STORAGE_UNAVAILABLE")
	}
	return res, nil
}

func (s *HTTPStorage) read(ctx context.Context, aead cipher.AEAD, id string) (storedFile, error) {
	data, err := s.readStoredEnvelope(ctx, "files", id, assetWireMax)
	if err != nil {
		return storedFile{}, err
	}
	return decodeStorageFile(aead, id, data)
}

func (s *HTTPStorage) readStoredEnvelope(ctx context.Context, collection, id string, limit int) ([]byte, error) {
	res, err := s.request(ctx, http.MethodGet, collection, id, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return nil, failure("RESOURCE_UNAVAILABLE")
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, failure("STORAGE_ACCESS_DENIED")
	default:
		return nil, failure("STORAGE_UNAVAILABLE")
	}
	encoding := res.Header.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		return nil, failure("UNSUPPORTED_STORAGE_FORMAT")
	}
	if res.ContentLength > int64(limit) {
		return nil, failure("LIMIT_EXCEEDED")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil {
		return nil, failure("STORAGE_UNAVAILABLE")
	}
	if len(data) > limit {
		return nil, failure("LIMIT_EXCEEDED")
	}
	return data, nil
}

func (s *HTTPStorage) putVerified(ctx context.Context, aead cipher.AEAD, file storedFile) (storedFile, error) {
	id := field[string](file.record, "id")
	wire, err := encodeStorageFile(aead, file)
	if err != nil {
		return storedFile{}, err
	}
	first, err := s.request(ctx, http.MethodGet, "files", id, nil)
	if err != nil {
		return storedFile{}, err
	}
	_ = first.Body.Close()
	if first.StatusCode != http.StatusNotFound {
		if first.StatusCode >= 200 && first.StatusCode < 300 {
			return storedFile{}, failure("STORAGE_FILE_ID_OCCUPIED")
		}
		return storedFile{}, failure("STORAGE_UNAVAILABLE")
	}
	res, err := s.request(ctx, http.MethodPut, "files", id, wire)
	if err != nil {
		return storedFile{}, failure("UNCONFIRMED")
	}
	_ = res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return storedFile{}, failure("UNCONFIRMED")
	}
	actual, err := s.read(ctx, aead, id)
	if err != nil {
		if Code(err) == "RESOURCE_UNAVAILABLE" || Code(err) == "STORAGE_UNAVAILABLE" {
			return storedFile{}, failure("UNCONFIRMED")
		}
		return storedFile{}, err
	}
	if !bytes.Equal(actual.data, file.data) || field[string](actual.record, "mimeType") != field[string](file.record, "mimeType") {
		return storedFile{}, failure("STORAGE_CONTENT_MISMATCH")
	}
	return actual, nil
}

func encodeStorageFile(aead cipher.AEAD, file storedFile) ([]byte, error) {
	metadata := make(Element, len(file.record))
	for key, value := range file.record {
		if key != "dataURL" {
			metadata[key] = value
		}
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	if len(raw) > assetMetaMax {
		return nil, failure("LIMIT_EXCEEDED")
	}
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	_, err = writer.Write(packStorageChunks(raw, []byte(field[string](file.record, "dataURL"))))
	if err = errors.Join(err, writer.Close()); err != nil {
		return nil, err
	}
	iv := make([]byte, aead.NonceSize())
	rand.Read(iv)
	wire := packStorageChunks([]byte(`{"version":2,"compression":"pako@1","encryption":"AES-GCM"}`), iv, aead.Seal(nil, iv, compressed.Bytes(), nil))
	if len(wire) > assetWireMax {
		return nil, failure("LIMIT_EXCEEDED")
	}
	return wire, nil
}

func decodeStorageFile(aead cipher.AEAD, id string, wire []byte) (storedFile, error) {
	chunks, err := splitStorageChunks(wire, 3)
	if err != nil {
		return storedFile{}, err
	}
	var encoding struct {
		Version     int
		Compression string
		Encryption  string
	}
	if len(chunks[0]) > 1024 || json.Unmarshal(chunks[0], &encoding) != nil || encoding.Version != 2 ||
		encoding.Compression != "pako@1" || encoding.Encryption != "AES-GCM" || len(chunks[1]) != aead.NonceSize() {
		return storedFile{}, failure("UNSUPPORTED_STORAGE_FORMAT")
	}
	compressed, err := aead.Open(nil, chunks[1], chunks[2], nil)
	if err != nil {
		return storedFile{}, failure("STORAGE_KEY_REJECTED")
	}
	source := bytes.NewReader(compressed)
	reader, err := zlib.NewReader(source)
	if err != nil {
		return storedFile{}, failure("INVALID_STORAGE_FILE")
	}
	data, err := io.ReadAll(io.LimitReader(reader, assetPlainMax+1))
	_ = reader.Close()
	if len(data) > assetPlainMax {
		return storedFile{}, failure("LIMIT_EXCEEDED")
	}
	if err != nil || source.Len() != 0 {
		return storedFile{}, failure("INVALID_STORAGE_FILE")
	}
	contents, err := splitStorageChunks(data, 2)
	if err != nil {
		return storedFile{}, err
	}
	var metadata Element
	if len(contents[0]) > assetMetaMax || json.Unmarshal(contents[0], &metadata) != nil || metadata == nil {
		return storedFile{}, failure("INVALID_STORAGE_FILE")
	}
	metadata.set("dataURL", string(contents[1]))
	return parseImageFile(metadata, id)
}

func packStorageChunks(chunks ...[]byte) []byte {
	frame := binary.BigEndian.AppendUint32(nil, 1)
	for _, chunk := range chunks {
		frame = binary.BigEndian.AppendUint32(frame, uint32(len(chunk)))
		frame = append(frame, chunk...)
	}
	return frame
}

func splitStorageChunks(frame []byte, count int) ([][]byte, error) {
	if len(frame) < 4 || binary.BigEndian.Uint32(frame) != 1 {
		return nil, failure("INVALID_STORAGE_FILE")
	}
	frame = frame[4:]
	chunks := make([][]byte, count)
	for i := range chunks {
		if len(frame) < 4 {
			return nil, failure("INVALID_STORAGE_FILE")
		}
		size := binary.BigEndian.Uint32(frame)
		frame = frame[4:]
		if uint64(size) > uint64(len(frame)) {
			return nil, failure("INVALID_STORAGE_FILE")
		}
		chunks[i], frame = frame[:size], frame[size:]
	}
	if len(frame) != 0 {
		return nil, failure("INVALID_STORAGE_FILE")
	}
	return chunks, nil
}

// ReadStoredScene authenticates the fork's storage-only snapshot. The
// clear counter is deliberately ignored and no live session is modified.
func (s *HTTPStorage) ReadStoredScene(ctx context.Context, invite Invite) ([]Element, error) {
	data, err := s.readStoredEnvelope(ctx, "rooms", invite.room, legacyFrameLimit)
	if err != nil {
		return nil, err
	}
	const counterBytes = 4
	header := counterBytes + invite.aead.NonceSize()
	if len(data) < header+invite.aead.Overhead() {
		return nil, failure("INVALID_STORAGE_SCENE")
	}
	plain, err := invite.aead.Open(nil, data[counterBytes:header], data[header:], nil)
	if err != nil {
		return nil, failure("STORAGE_KEY_REJECTED")
	}
	var elements []Element
	if json.Unmarshal(plain, &elements) != nil {
		return nil, failure("INVALID_STORAGE_SCENE")
	}
	if err := validateElements(elements); err != nil {
		return nil, err
	}
	return elements, nil
}
