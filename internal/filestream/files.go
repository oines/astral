// Package filestream stores references and transfers bytes directly between a
// source Computer and the consumer. It has no Server filesystem asset directory.
package filestream

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"sync"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type Service struct {
	Store *persistence.Store
	Hub   *computers.Hub
}

const modelImageLimit = 20 << 20

// ModelImage selects raster candidates for Core. Keep the original media type
// for browser previews even when the model only receives a file reference.
func ModelImage(ref domain.FileRef) bool {
	if ref.SourceBootID != "" && ref.Size > modelImageLimit {
		return false
	}
	mediaType, _, _ := strings.Cut(ref.MediaType, ";")
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png", "image/apng", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-ms-bmp":
		return true
	default:
		return false
	}
}

func URL(ref domain.FileRef) string { return "astral-file://" + ref.ComputerID + "/" + ref.ID }
func Parse(raw string) (computerID, id string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "astral-file" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", "", domain.Invalid("invalid Computer file reference")
	}
	id = strings.TrimPrefix(u.Path, "/")
	if id == "" || strings.Contains(id, "/") {
		return "", "", domain.Invalid("invalid file reference identity")
	}
	return u.Host, id, nil
}

// PathURL names a live file on its Computer without registering server state.
func PathURL(computerID, path string) string {
	locator := url.URL{Scheme: "astral-file", Host: computerID, RawQuery: url.Values{"path": {path}}.Encode()}
	return locator.String()
}

// source resolves a command path on its original binding, or a URI on the
// explicitly named Computer under the caller's current session permissions.
func (s *Service) source(ctx context.Context, b domain.ExecutionBinding, path, uri string) (domain.ExecutionBinding, domain.FileRef, func(), error) {
	if s.Hub == nil {
		return b, domain.FileRef{}, nil, domain.Offline("Computers disabled")
	}
	ref := domain.FileRef{AgentID: b.AgentID, ComputerID: b.ComputerID, Path: path}
	if uri == "" {
		if b.GrantID == "" || path == "" {
			return b, ref, nil, domain.Invalid("a Computer path requires the original command binding")
		}
		return b, ref, nil, nil
	}
	u, err := url.Parse(uri)
	if err != nil {
		return b, ref, nil, domain.Invalid("invalid Computer file URI")
	}
	if u.RawQuery != "" {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || u.Scheme != "astral-file" || u.Host == "" || u.User != nil || u.Path != "" || u.Fragment != "" || len(query) != 1 || len(query["path"]) != 1 || query.Get("path") == "" || strings.ContainsRune(query.Get("path"), 0) {
			return b, ref, nil, domain.Invalid("invalid Computer file path URI")
		}
		ref.ComputerID, ref.Path = u.Host, query.Get("path")
	} else {
		ref, err = s.Get(ctx, b.AgentID, uri)
		if err != nil {
			return b, ref, nil, err
		}
	}
	b, release, err := s.Hub.Acquire(ctx, b.AgentID, b.SessionID, ref.ComputerID, "")
	return b, ref, release, err
}

func (s *Service) StatSource(ctx context.Context, b domain.ExecutionBinding, path, uri string) (domain.FileRef, error) {
	b, ref, release, err := s.source(ctx, b, path, uri)
	if release != nil {
		defer release()
	}
	if err != nil || ref.Version != "" {
		return ref, err
	}
	var info computers.FileInfo
	err = s.Hub.JSON(ctx, "file.stat", computers.Call{Binding: b, Path: ref.Path}, &info)
	ref.Path, ref.DisplayName, ref.MediaType, ref.Size = info.Path, info.Name, info.MediaType, info.Size
	return ref, err
}

func (s *Service) OpenSource(ctx context.Context, b domain.ExecutionBinding, path, uri string) (computers.FileInfo, io.ReadCloser, error) {
	b, ref, release, err := s.source(ctx, b, path, uri)
	if err != nil {
		return computers.FileInfo{}, nil, err
	}
	info, body, err := s.open(ctx, computers.Call{Binding: b, Path: ref.Path, Version: ref.Version}, release)
	if ref.ID != "" {
		// A stored attachment may have a verified media type that differs from
		// its on-disk extension. The daemon supplies the current byte length.
		info.Name, info.MediaType = ref.DisplayName, ref.MediaType
	}
	return info, body, err
}
func (s *Service) Upload(ctx context.Context, b domain.ExecutionBinding, name string, body io.Reader) (domain.FileRef, error) {
	_, stream, err := s.Hub.Call(ctx, "file.upload", computers.Call{Binding: b, Path: name}, body)
	if err != nil {
		return domain.FileRef{}, err
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, 64<<10))
	if err != nil {
		return domain.FileRef{}, err
	}
	var info computers.FileInfo
	if err = json.Unmarshal(raw, &info); err != nil {
		return domain.FileRef{}, err
	}
	return s.save(ctx, b, "", info)
}

// Reference records a Desktop file in place. The Daemon supplies all metadata.
func (s *Service) Reference(ctx context.Context, b domain.ExecutionBinding, path string) (domain.FileRef, error) {
	var info computers.FileInfo
	if err := s.Hub.JSON(ctx, "file.stat", computers.Call{Binding: b, Path: path, Reference: true}, &info); err != nil {
		return domain.FileRef{}, err
	}
	if info.Version == "" {
		return domain.FileRef{}, domain.Conflict("the local Daemon does not support references")
	}
	if err := s.Hub.Validate(ctx, b); err != nil {
		return domain.FileRef{}, err
	}
	return s.save(ctx, b, b.BootID, info)
}

func (s *Service) save(ctx context.Context, b domain.ExecutionBinding, bootID string, info computers.FileInfo) (domain.FileRef, error) {
	ref := domain.FileRef{Meta: domain.Meta{ID: domain.ID("file")}, AgentID: b.AgentID, ComputerID: b.ComputerID, SourceBootID: bootID, Path: info.Path,
		DisplayName: info.Name, MediaType: info.MediaType, Size: info.Size, Version: info.Version}
	err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.RequireActiveAgent(ctx, b.AgentID); err != nil {
			return err
		}
		if bootID != "" {
			var session domain.Session
			if err := tx.Get(ctx, "sessions", b.SessionID, &session); err != nil {
				return err
			}
			if session.ComputerID != b.ComputerID || session.AgentID != b.AgentID || session.Archived || session.Deletion != nil {
				return domain.Conflict("the Session changed while referencing a file")
			}
		}
		return tx.Save(ctx, "files", &ref.Meta, &ref)
	})
	return ref, err
}

// CheckOriginals pins the selected Desktop Daemon once for the entire draft.
// Image preparation already checks the file version when reading the pixels.
func (s *Service) CheckOriginals(ctx context.Context, sessionID string, files []domain.FileRef) (*domain.ExecutionBinding, error) {
	var source *domain.ExecutionBinding
	for i := range files {
		ref := &files[i]
		if ref.SourceBootID == "" {
			continue
		}
		if source == nil {
			var session domain.Session
			if err := s.Store.Get(ctx, "sessions", sessionID, &session); err != nil {
				return nil, err
			}
			if session.ComputerID != ref.ComputerID {
				return nil, domain.Conflict("the Session no longer targets the original Computer")
			}
			binding, err := s.Hub.Bind(ctx, ref.AgentID, sessionID, ref.ComputerID, "")
			if err != nil {
				return nil, err
			}
			source = &binding
		}
		if ref.ComputerID != source.ComputerID || ref.SourceBootID != source.BootID || ref.Version == "" {
			return nil, domain.Conflict("the local Computer changed; select the original again")
		}
		if !ModelImage(*ref) {
			var current computers.FileInfo
			if err := s.Hub.JSON(ctx, "file.stat", computers.Call{Binding: *source, Path: ref.Path, Version: ref.Version}, &current); err != nil {
				return nil, domain.Conflict("the original file changed or is no longer available")
			}
		}
	}
	return source, nil
}

func (s *Service) Get(ctx context.Context, agentID, raw string) (domain.FileRef, error) {
	if s.Hub == nil {
		return domain.FileRef{}, domain.Offline("Computers disabled")
	}
	computerID, id, err := Parse(raw)
	if err != nil {
		return domain.FileRef{}, err
	}
	var ref domain.FileRef
	if err = s.Store.Get(ctx, "files", id, &ref); err != nil {
		return ref, err
	}
	if ref.AgentID != agentID || ref.ComputerID != computerID {
		return ref, domain.Forbidden("file reference is outside this agent's view")
	}
	return ref, nil
}
func (s *Service) Read(ctx context.Context, agentID, sessionID, raw string, offset int64, length *int64) (domain.FileRef, computers.FileInfo, io.ReadCloser, error) {
	return s.read(ctx, agentID, sessionID, raw, offset, length, false)
}

// Pin the Daemon boot only while preparing a new input. Historical reads
// still require the same Computer, permission and original file version.
func (s *Service) read(ctx context.Context, agentID, sessionID, raw string, offset int64, length *int64, submitting bool) (domain.FileRef, computers.FileInfo, io.ReadCloser, error) {
	ref, err := s.Get(ctx, agentID, raw)
	if err != nil {
		return ref, computers.FileInfo{}, nil, err
	}
	b, release, err := s.Hub.Acquire(ctx, agentID, sessionID, ref.ComputerID, "")
	if err != nil {
		return ref, computers.FileInfo{}, nil, err
	}
	if submitting && ref.SourceBootID != "" && ref.SourceBootID != b.BootID {
		if release != nil {
			release()
		}
		return ref, computers.FileInfo{}, nil, domain.Conflict("the local Computer restarted")
	}
	info, stream, err := s.open(ctx, computers.Call{Binding: b, Path: ref.Path, Version: ref.Version, Offset: offset, Length: length}, release)
	return ref, info, stream, err
}

// ReleaseOnClose keeps the Computer in use when a stream outlives the
// handler that opened it. Closing is also used to interrupt cancelled reads.
func ReleaseOnClose(stream io.ReadCloser, release func()) io.ReadCloser {
	if release == nil {
		return stream
	}
	return &sourceStream{stream, sync.OnceFunc(release)}
}

type sourceStream struct {
	io.ReadCloser
	release func()
}

func (s *sourceStream) Close() error {
	defer s.release()
	return s.ReadCloser.Close()
}

func (s *Service) open(ctx context.Context, call computers.Call, release func()) (computers.FileInfo, io.ReadCloser, error) {
	meta, stream, err := s.Hub.Call(ctx, "file.read", call, nil)
	if err != nil {
		if release != nil {
			release()
		}
		return computers.FileInfo{}, nil, err
	}
	stream = ReleaseOnClose(stream, release)
	var info computers.FileInfo
	if err := json.Unmarshal(meta, &info); err != nil {
		_ = stream.Close()
		return info, nil, err
	}
	return info, stream, nil
}

// FreezeImages replaces file references with self-contained images in place.
// It preserves the order of the remaining parts when a preview is unavailable.
func (s *Service) FreezeImages(ctx context.Context, agentID, sessionID string, parts []core.Content) ([]core.Content, error) {
	frozen := parts[:0]
	for _, part := range parts {
		if part.Type != "image" || len(part.Data) > 0 {
			frozen = append(frozen, part)
			continue
		}
		ref, _, stream, err := s.read(ctx, agentID, sessionID, part.URL, 0, nil, true)
		if err != nil {
			return nil, err
		}
		if ref.Version == "" {
			_ = stream.Close()
			return nil, domain.Invalid("model images require a source Computer snapshot")
		}
		if !ModelImage(ref) {
			_ = stream.Close()
			return nil, domain.Invalid("file reference is not an image")
		}
		bytes, err := io.ReadAll(io.LimitReader(stream, modelImageLimit+1))
		_ = stream.Close()
		if err != nil {
			return nil, err
		}
		if len(bytes) > modelImageLimit {
			return nil, domain.Invalid("image exceeds the 20 MiB model input limit")
		}
		// Only the visual input is optional. The original must still pass
		// authorization, snapshot, read and size checks above.
		image, err := PrepareImage(ctx, bytes, core.ImageOptions{})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		image.URL = part.URL
		frozen = append(frozen, image)
	}
	return frozen, nil
}

// PrepareImage freezes bytes already available at admission, such as an
// inline attachment, using the same representation as FreezeImages.
func PrepareImage(ctx context.Context, data []byte, options core.ImageOptions) (core.Content, error) {
	processed, err := core.ProcessImage(ctx, data, options)
	if err != nil {
		return core.Content{}, err
	}
	if processed.IsError {
		return core.Content{}, domain.Invalid(processed.Content[0].Text)
	}
	return processed.Content[1], nil
}
