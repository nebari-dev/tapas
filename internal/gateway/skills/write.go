package skills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"slices"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// keep records the skill at p of owner's home, read whole, as a version
// of kind (keep, or remove before its folder is deleted).
func (a *API) keep(ctx context.Context, actor model.Actor, owner, p, kind string) (store.SkillVersion, error) {
	f, err := readFolder(ctx, a.Homes, owner, p)
	switch {
	case errors.Is(err, errTooLarge):
		return store.SkillVersion{}, problem.FieldError("body.path", reasons.MsgSkillTooLarge, tooLarge)
	case errors.Is(err, fs.ErrNotExist):
		return store.SkillVersion{}, notFound()
	case err != nil:
		return store.SkillVersion{}, unreadable(owner, err)
	}
	return a.DB.Skills().AddVersion(ctx, actor, store.SkillVersion{Owner: owner, Path: p, Kind: kind, Digest: f.Digest, Files: f.Files})
}

// remove keeps what the skill at p holds as a version of kind remove,
// which puts it back, then deletes its folder.
func (a *API) remove(ctx context.Context, actor model.Actor, owner, p string) (store.SkillVersion, error) {
	v, err := a.keep(ctx, actor, owner, p, store.SkillRemove)
	if err != nil {
		return store.SkillVersion{}, err
	}
	if err := a.Homes.RemoveFolder(ctx, owner, p); err != nil {
		return store.SkillVersion{}, unreadable(owner, err)
	}
	return v, nil
}

// write puts fileset in the folder p of owner's home, in place of what it
// holds with replace and only where nothing is without, then records it as
// a version of kind.
func (a *API) write(ctx context.Context, actor model.Actor, owner, p, kind string, fileset map[string][]byte, replace bool) (store.SkillVersion, error) {
	archive, total, err := tarball(fileset)
	if err != nil {
		return store.SkillVersion{}, err
	}
	_, err = a.Homes.Unpack(ctx, owner, p, archive, files.UploadLimits{Bytes: total, Entries: len(fileset)}, replace)
	switch {
	case errors.Is(err, files.ErrExists) && !replace:
		return store.SkillVersion{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillExists))
	case errors.Is(err, files.ErrExists):
		// Something other than a folder is at p, such as a link.
		return store.SkillVersion{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillNotAFolder))
	case err != nil:
		return store.SkillVersion{}, unreadable(owner, err)
	}
	return a.DB.Skills().AddVersion(ctx, actor, store.SkillVersion{Owner: owner, Path: p, Kind: kind, Digest: digest(fileset), Files: fileset})
}

// tarball is fileset as a gzipped tar of plain files, and its bytes.
func tarball(fileset map[string][]byte) (*bytes.Buffer, int64, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	var total int64
	for _, name := range slices.Sorted(maps.Keys(fileset)) {
		b := fileset[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
			return nil, 0, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, 0, err
		}
		total += int64(len(b))
	}
	if err := tw.Close(); err != nil {
		return nil, 0, err
	}
	return &buf, total, zw.Close()
}
