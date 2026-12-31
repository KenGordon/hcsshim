package plan9server

import (
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/hugelgupf/p9/fsimpl/templatefs"
	"github.com/hugelgupf/p9/linux"
	"github.com/hugelgupf/p9/p9"
	"golang.org/x/sys/unix"
)

// shareFS is the tree served for one share on macOS: a read-only root
// directory holding only the share, under its name (attach names are walked
// from the root, as with the Linux helper's tmpfs). Everything below it is
// reached through an [os.Root], which keeps every operation inside the
// shared directory, through symlinks and ".." included: the confinement the
// Linux helper gets from a mount namespace and chroot, which macOS lacks.
type shareFS struct {
	name    string
	root    *os.Root
	ro      bool
	allowed map[string]bool // nil: every entry of the share
}

func newShareFS(share Share) (*shareFS, error) {
	root, err := os.OpenRoot(share.Path)
	if err != nil {
		return nil, err
	}
	fs := &shareFS{name: share.Name, root: root, ro: share.ReadOnly}
	if len(share.AllowedFiles) > 0 {
		fs.allowed = make(map[string]bool)
		for _, n := range share.AllowedFiles {
			if !validName(n) {
				root.Close()
				return nil, errors.New("invalid file name " + n)
			}
			fs.allowed[n] = true
		}
	}
	return fs, nil
}

// Attach implements p9.Attacher.
func (fs *shareFS) Attach() (p9.File, error) { return &rootFile{fs: fs, top: true}, nil }

func (fs *shareFS) Close() error { return fs.root.Close() }

// visible reports whether name, an entry of the directory at rel, may be
// reached: with AllowedFiles, only those entries of the share's top level.
func (fs *shareFS) visible(rel, name string) bool {
	return fs.allowed == nil || rel != "." || fs.allowed[name]
}

// mutable reports whether entries may be added to or removed from the
// directory at rel. With AllowedFiles the share's top level is fixed, as on
// Linux, where it is a read-only tmpfs.
func (fs *shareFS) mutable(rel string) error {
	if fs.ro || (fs.allowed != nil && rel == ".") {
		return linux.EROFS
	}
	return nil
}

// rootFile is a file in a shareFS: the top directory, or rel, a path
// relative to the share.
type rootFile struct {
	templatefs.NoopFile

	fs   *shareFS
	top  bool
	rel  string
	f    *os.File
	ents []string // directory entries, read on the first Readdir
}

var _ p9.File = &rootFile{}

func (r *rootFile) child(name string) (*rootFile, error) {
	if !validName(name) {
		return nil, linux.EINVAL
	}
	if r.top {
		if name != r.fs.name {
			return nil, linux.ENOENT
		}
		return &rootFile{fs: r.fs, rel: "."}, nil
	}
	if !r.fs.visible(r.rel, name) {
		return nil, linux.ENOENT
	}
	return &rootFile{fs: r.fs, rel: path.Join(r.rel, name)}, nil
}

func (r *rootFile) stat() (*syscall.Stat_t, error) {
	var fi os.FileInfo
	var err error
	switch {
	case r.top:
		fi, err = r.fs.root.Lstat(".")
	case r.f != nil:
		fi, err = r.f.Stat()
	default:
		fi, err = r.fs.root.Lstat(r.rel)
	}
	if err != nil {
		return nil, errno(err)
	}
	st := *fi.Sys().(*syscall.Stat_t)
	if r.top {
		st.Mode = syscall.S_IFDIR | 0o555
		st.Ino = 1<<63 | st.Ino
		st.Nlink = 2
	}
	return &st, nil
}

func qidOf(st *syscall.Stat_t) p9.QID {
	return p9.QID{
		Type: p9.FileMode(st.Mode).QIDType(),
		Path: st.Ino,
	}
}

// Walk implements p9.File.
func (r *rootFile) Walk(names []string) ([]p9.QID, p9.File, error) {
	if len(names) == 0 {
		return nil, &rootFile{fs: r.fs, top: r.top, rel: r.rel}, nil
	}
	qids := make([]p9.QID, 0, len(names))
	cur := r
	for _, name := range names {
		next, err := cur.child(name)
		if err != nil {
			return nil, nil, err
		}
		st, err := next.stat()
		if err != nil {
			return nil, nil, err
		}
		qids = append(qids, qidOf(st))
		cur = next
	}
	return qids, cur, nil
}

// GetAttr implements p9.File.
func (r *rootFile) GetAttr(req p9.AttrMask) (p9.QID, p9.AttrMask, p9.Attr, error) {
	st, err := r.stat()
	if err != nil {
		return p9.QID{}, p9.AttrMask{}, p9.Attr{}, err
	}
	attr := p9.Attr{
		Mode:             p9.FileMode(st.Mode),
		UID:              p9.UID(st.Uid),
		GID:              p9.GID(st.Gid),
		NLink:            p9.NLink(st.Nlink),
		RDev:             p9.Dev(st.Rdev),
		Size:             uint64(st.Size),
		BlockSize:        uint64(st.Blksize),
		Blocks:           uint64(st.Blocks),
		ATimeSeconds:     uint64(st.Atimespec.Sec),
		ATimeNanoSeconds: uint64(st.Atimespec.Nsec),
		MTimeSeconds:     uint64(st.Mtimespec.Sec),
		MTimeNanoSeconds: uint64(st.Mtimespec.Nsec),
		CTimeSeconds:     uint64(st.Ctimespec.Sec),
		CTimeNanoSeconds: uint64(st.Ctimespec.Nsec),
	}
	return qidOf(st), req, attr, nil
}

// The Linux open(2) flags a 9P2000.L client sends besides the access mode.
const (
	linuxOTrunc  = 0x200
	linuxOAppend = 0x400
)

// osFlags translates 9P2000.L (Linux) open flags to this host's.
func (r *rootFile) osFlags(mode p9.OpenFlags) (int, error) {
	flags := mode.OSFlags()
	if mode&linuxOTrunc != 0 {
		flags |= os.O_TRUNC
	}
	if mode&linuxOAppend != 0 {
		flags |= os.O_APPEND
	}
	if r.fs.ro && (mode.Mode() != p9.ReadOnly || flags&os.O_TRUNC != 0) {
		return 0, linux.EROFS
	}
	return flags, nil
}

// Open implements p9.File.
func (r *rootFile) Open(mode p9.OpenFlags) (p9.QID, uint32, error) {
	st, err := r.stat()
	if err != nil {
		return p9.QID{}, 0, err
	}
	if r.top {
		if mode.Mode() != p9.ReadOnly {
			return p9.QID{}, 0, linux.EROFS
		}
		return qidOf(st), 0, nil
	}
	flags, err := r.osFlags(mode)
	if err != nil {
		return p9.QID{}, 0, err
	}
	f, err := r.fs.root.OpenFile(r.rel, flags|unix.O_NOFOLLOW, 0)
	if err != nil {
		return p9.QID{}, 0, errno(err)
	}
	r.f = f
	return qidOf(st), 0, nil
}

// ReadAt implements p9.File.
func (r *rootFile) ReadAt(p []byte, offset int64) (int, error) {
	if r.f == nil {
		return 0, linux.EBADF
	}
	n, err := r.f.ReadAt(p, offset)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, errno(err)
}

// WriteAt implements p9.File.
func (r *rootFile) WriteAt(p []byte, offset int64) (int, error) {
	if r.f == nil {
		return 0, linux.EBADF
	}
	var n int
	var err error
	if isAppend(r.f) {
		n, err = r.f.Write(p)
	} else {
		n, err = r.f.WriteAt(p, offset)
	}
	return n, errno(err)
}

func isAppend(f *os.File) bool {
	fl, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	return err == nil && fl&unix.O_APPEND != 0
}

// FSync implements p9.File.
func (r *rootFile) FSync() error {
	if r.f == nil {
		return nil
	}
	return errno(r.f.Sync())
}

// Close implements p9.File.
func (r *rootFile) Close() error {
	if r.f != nil {
		return r.f.Close()
	}
	return nil
}

// Create implements p9.File.
func (r *rootFile) Create(name string, mode p9.OpenFlags, perm p9.FileMode, _ p9.UID, _ p9.GID) (p9.File, p9.QID, uint32, error) {
	c, err := r.newEntry(name)
	if err != nil {
		return nil, p9.QID{}, 0, err
	}
	flags, err := c.osFlags(mode)
	if err != nil {
		return nil, p9.QID{}, 0, err
	}
	f, err := r.fs.root.OpenFile(c.rel, flags|os.O_CREATE|os.O_EXCL, perm.Permissions().OSMode())
	if err != nil {
		return nil, p9.QID{}, 0, errno(err)
	}
	c.f = f
	st, err := c.stat()
	if err != nil {
		f.Close()
		return nil, p9.QID{}, 0, err
	}
	return c, qidOf(st), 0, nil
}

// newEntry returns the file for a new entry name in r, if r may change.
func (r *rootFile) newEntry(name string) (*rootFile, error) {
	if r.top {
		return nil, linux.EROFS
	}
	if err := r.fs.mutable(r.rel); err != nil {
		return nil, err
	}
	return r.child(name)
}

func (r *rootFile) qidOfEntry(c *rootFile) (p9.QID, error) {
	st, err := c.stat()
	if err != nil {
		return p9.QID{}, err
	}
	return qidOf(st), nil
}

// Mkdir implements p9.File.
func (r *rootFile) Mkdir(name string, perm p9.FileMode, _ p9.UID, _ p9.GID) (p9.QID, error) {
	c, err := r.newEntry(name)
	if err != nil {
		return p9.QID{}, err
	}
	if err := r.fs.root.Mkdir(c.rel, perm.Permissions().OSMode()); err != nil {
		return p9.QID{}, errno(err)
	}
	return r.qidOfEntry(c)
}

// Symlink implements p9.File. The link may point anywhere; following it
// still cannot leave the share.
func (r *rootFile) Symlink(target, name string, _ p9.UID, _ p9.GID) (p9.QID, error) {
	c, err := r.newEntry(name)
	if err != nil {
		return p9.QID{}, err
	}
	if err := r.fs.root.Symlink(target, c.rel); err != nil {
		return p9.QID{}, errno(err)
	}
	return r.qidOfEntry(c)
}

// Link implements p9.File.
func (r *rootFile) Link(target p9.File, name string) error {
	t, ok := target.(*rootFile)
	if !ok || t.top || t.fs != r.fs {
		return linux.EXDEV
	}
	c, err := r.newEntry(name)
	if err != nil {
		return err
	}
	return errno(r.fs.root.Link(t.rel, c.rel))
}

// RenameAt implements p9.File.
func (r *rootFile) RenameAt(oldName string, newDir p9.File, newName string) error {
	d, ok := newDir.(*rootFile)
	if !ok || d.fs != r.fs {
		return linux.EXDEV
	}
	from, err := r.newEntry(oldName)
	if err != nil {
		return err
	}
	to, err := d.newEntry(newName)
	if err != nil {
		return err
	}
	return errno(r.fs.root.Rename(from.rel, to.rel))
}

// Renamed implements p9.File.
func (r *rootFile) Renamed(parent p9.File, newName string) {
	if p, ok := parent.(*rootFile); ok && !p.top {
		r.rel = path.Join(p.rel, newName)
	}
}

// UnlinkAt implements p9.File.
func (r *rootFile) UnlinkAt(name string, _ uint32) error {
	c, err := r.newEntry(name)
	if err != nil {
		return err
	}
	return errno(r.fs.root.Remove(c.rel))
}

// Readlink implements p9.File.
func (r *rootFile) Readlink() (string, error) {
	if r.top {
		return "", linux.EINVAL
	}
	s, err := r.fs.root.Readlink(r.rel)
	return s, errno(err)
}

// SetAttr implements p9.File: size, permissions and times. Ownership is not
// changed: the server runs as the user.
func (r *rootFile) SetAttr(valid p9.SetAttrMask, attr p9.SetAttr) error {
	if valid.Empty() {
		return nil
	}
	if r.top || r.fs.ro {
		return linux.EROFS
	}
	if valid.UID || valid.GID {
		return linux.EPERM
	}
	if valid.Size {
		var err error
		if r.f != nil {
			err = r.f.Truncate(int64(attr.Size))
		} else {
			var f *os.File
			if f, err = r.fs.root.OpenFile(r.rel, os.O_WRONLY|unix.O_NOFOLLOW, 0); err == nil {
				err = f.Truncate(int64(attr.Size))
				f.Close()
			}
		}
		if err != nil {
			return errno(err)
		}
	}
	if valid.Permissions {
		if err := r.fs.root.Chmod(r.rel, attr.Permissions.Permissions().OSMode()); err != nil {
			return errno(err)
		}
	}
	if valid.ATime || valid.MTime {
		st, err := r.stat()
		if err != nil {
			return err
		}
		now := time.Now()
		atime := time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec)
		mtime := time.Unix(st.Mtimespec.Sec, st.Mtimespec.Nsec)
		if valid.ATime {
			atime = now
			if valid.ATimeNotSystemTime {
				atime = time.Unix(int64(attr.ATimeSeconds), int64(attr.ATimeNanoSeconds))
			}
		}
		if valid.MTime {
			mtime = now
			if valid.MTimeNotSystemTime {
				mtime = time.Unix(int64(attr.MTimeSeconds), int64(attr.MTimeNanoSeconds))
			}
		}
		if err := r.fs.root.Chtimes(r.rel, atime, mtime); err != nil {
			return errno(err)
		}
	}
	return nil
}

// Readdir implements p9.File. Offsets are positions in the directory's
// entries as read by the first Readdir (or a Readdir at offset 0).
func (r *rootFile) Readdir(offset uint64, count uint32) (p9.Dirents, error) {
	if r.ents == nil || offset == 0 {
		if r.top {
			r.ents = []string{r.fs.name}
		} else {
			if r.f == nil {
				return nil, linux.EBADF
			}
			if _, err := r.f.Seek(0, io.SeekStart); err != nil {
				return nil, errno(err)
			}
			names, err := r.f.Readdirnames(-1)
			if err != nil {
				return nil, errno(err)
			}
			r.ents = r.ents[:0]
			for _, n := range names {
				if r.fs.visible(r.rel, n) {
					r.ents = append(r.ents, n)
				}
			}
		}
	}
	var out p9.Dirents
	for i := offset; i < uint64(len(r.ents)) && len(out) < int(count); i++ {
		c, err := r.child(r.ents[i])
		if err != nil {
			continue
		}
		st, err := c.stat()
		if err != nil {
			continue // removed since the directory was read
		}
		q := qidOf(st)
		out = append(out, p9.Dirent{QID: q, Type: q.Type, Name: r.ents[i], Offset: i + 1})
	}
	return out, nil
}

// StatFS implements p9.File.
func (r *rootFile) StatFS() (p9.FSStat, error) {
	f, err := r.fs.root.Open(".")
	if err != nil {
		return p9.FSStat{}, errno(err)
	}
	defer f.Close()
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &s); err != nil {
		return p9.FSStat{}, errno(err)
	}
	return p9.FSStat{
		Type:            0x01021997, // V9FS_MAGIC
		BlockSize:       s.Bsize,
		Blocks:          s.Blocks,
		BlocksFree:      s.Bfree,
		BlocksAvailable: s.Bavail,
		Files:           s.Files,
		FilesFree:       s.Ffree,
		NameLength:      255,
	}, nil
}

// darwinToLinux maps macOS errno values above 34 (where the two numberings
// part) to Linux's, which 9P2000.L clients expect.
var darwinToLinux = map[syscall.Errno]linux.Errno{
	syscall.EAGAIN:       linux.EAGAIN,
	syscall.ELOOP:        linux.ELOOP,
	syscall.ENAMETOOLONG: linux.ENAMETOOLONG,
	syscall.ENOTEMPTY:    linux.ENOTEMPTY,
	syscall.EDQUOT:       linux.EDQUOT,
	syscall.ENOSYS:       linux.ENOSYS,
	syscall.ENOTSUP:      linux.ENOTSUP,
	syscall.EOPNOTSUPP:   linux.EOPNOTSUPP,
	syscall.ENOATTR:      linux.ENODATA,
	syscall.ETIMEDOUT:    linux.ETIMEDOUT,
	syscall.EOVERFLOW:    linux.EOVERFLOW,
	syscall.EILSEQ:       linux.EILSEQ,
	syscall.ECANCELED:    linux.ECANCELED,
}

// errno converts an error from the host to a Linux errno for the guest.
// An attempt to leave the share through a symlink or ".." is EACCES.
func errno(err error) error {
	if err == nil {
		return nil
	}
	var le linux.Errno
	if errors.As(err, &le) {
		return le
	}
	var e syscall.Errno
	if errors.As(err, &e) {
		if e <= 34 {
			return linux.Errno(e)
		}
		if l, ok := darwinToLinux[e]; ok {
			return l
		}
		return linux.EIO
	}
	if strings.Contains(err.Error(), "escapes from parent") {
		return linux.EACCES
	}
	return err
}
