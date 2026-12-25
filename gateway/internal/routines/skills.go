package routines

// Skills beyond the one SKILL.md of a version (D-165). A version with no extra skill is stored, hashed
// and sent exactly as before, so every older version still verifies. A version with extra skills
// keeps each in skills/<name>/SKILL.md inside the version folder, and its digest covers them.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
)

// MaxExtraSkills and MaxSkillBytes bound the extra skills of one version.
const (
	MaxExtraSkills = 7
	MaxSkillsTotal = 256 << 10
)

var extraSkillRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// NamedSkill is one extra skill: its name and its SKILL.md text.
type NamedSkill struct {
	Name    string
	Content []byte
}

// DigestSkills is Digest when there are no extra skills. Otherwise it is a separate SHA-256, with its
// own domain line, over agent.md, SKILL.md and every extra skill in name order, each with its length.
// The domain line means no value of the one form can equal a value of the other.
func DigestSkills(agent, skill []byte, extras []NamedSkill) string {
	if len(extras) == 0 {
		return Digest(agent, skill)
	}
	sorted := append([]NamedSkill{}, extras...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	h := sha256.New()
	h.Write([]byte("acpcode-routine-skills-v1\n"))
	parts := [][]byte{agent, skill}
	for _, s := range sorted {
		parts = append(parts, []byte(s.Name), s.Content)
	}
	for _, part := range parts {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ValidExtraSkills checks the extra skills of a version: names, count, each size and the total.
func ValidExtraSkills(extras []NamedSkill) error {
	if len(extras) > MaxExtraSkills {
		return fmt.Errorf("at most %d extra skills", MaxExtraSkills)
	}
	total := 0
	seen := map[string]bool{}
	for _, s := range extras {
		if !extraSkillRE.MatchString(s.Name) || len(s.Name) > 64 {
			return errors.New("a skill name is lowercase kebab-case, at most 64 characters")
		}
		if seen[s.Name] {
			return errors.New("a skill name is used twice")
		}
		seen[s.Name] = true
		if len(s.Content) > MaxFileBytes {
			return fmt.Errorf("a skill is over %d bytes", MaxFileBytes)
		}
		total += len(s.Content)
	}
	if total > MaxSkillsTotal {
		return errors.New("the skills are over 256 KiB in all")
	}
	return nil
}

// WriteVersionSkills saves version n with its extra skills. With none it is WriteVersion. The skills
// folder is written inside the version folder before the version is complete, so a failed write
// removes the whole version, as WriteVersion does.
func (s *Store) WriteVersionSkills(id string, version int64, agent, skill []byte, extras []NamedSkill) (string, error) {
	if len(extras) == 0 {
		return s.WriteVersion(id, version, agent, skill)
	}
	if err := ValidExtraSkills(extras); err != nil {
		return "", err
	}
	if !ValidID(id) || version < 1 {
		return "", errors.New("routine id or version is not valid")
	}
	if len(agent) > MaxFileBytes || len(skill) > MaxFileBytes {
		return "", fmt.Errorf("a file is over %d bytes", MaxFileBytes)
	}
	if _, err := s.checkDir(id); err != nil {
		return "", err
	}
	if err := s.root.Mkdir(id, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("routine folder: %w", err)
	}
	if ok, err := s.checkDir(id); err != nil || !ok {
		return "", errors.New("routine folder is not a folder")
	}
	vname := id + "/v" + fmt.Sprint(version)
	if err := s.root.Mkdir(vname, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", ErrExists
		}
		return "", fmt.Errorf("version folder: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = s.root.RemoveAll(vname)
		}
	}()
	if err := s.writeFile(vname+"/agent.md", agent); err != nil {
		return "", err
	}
	if err := s.writeFile(vname+"/SKILL.md", skill); err != nil {
		return "", err
	}
	if err := s.root.Mkdir(vname+"/skills", 0o700); err != nil {
		return "", fmt.Errorf("skills folder: %w", err)
	}
	for _, sk := range extras {
		dir := vname + "/skills/" + sk.Name
		if err := s.root.Mkdir(dir, 0o700); err != nil {
			return "", fmt.Errorf("skill folder: %w", err)
		}
		if err := s.writeFile(dir+"/SKILL.md", sk.Content); err != nil {
			return "", err
		}
	}
	ok = true
	return DigestSkills(agent, skill, extras), nil
}

// ReadVersionSkills reads version n with its extra skills and checks the digest. A version with no
// skills folder reads as a version with none, so older versions are unchanged.
func (s *Store) ReadVersionSkills(id string, version int64, wantDigest string) (agent, skill []byte, extras []NamedSkill, err error) {
	agent, skill, err = s.ReadVersion(id, version, wantDigest)
	if err == nil {
		return agent, skill, nil, nil
	}
	if !errors.Is(err, ErrDigest) {
		return nil, nil, nil, err
	}
	// The digest with no extras did not match: the version may hold skills.
	agent, skill, err = s.readRaw(id, version)
	if err != nil {
		return nil, nil, nil, err
	}
	extras, err = s.readExtras(id, version)
	if err != nil {
		return nil, nil, nil, err
	}
	if DigestSkills(agent, skill, extras) != wantDigest {
		return nil, nil, nil, ErrDigest
	}
	return agent, skill, extras, nil
}

// readRaw reads a version's two files without a digest check.
func (s *Store) readRaw(id string, version int64) (agent, skill []byte, err error) {
	vname := id + "/v" + fmt.Sprint(version)
	if agent, err = s.readFile(vname + "/agent.md"); err != nil {
		return nil, nil, err
	}
	if skill, err = s.readFile(vname + "/SKILL.md"); err != nil {
		return nil, nil, err
	}
	return agent, skill, nil
}

// readExtras reads each skill folder of a version, in name order. A link or a file that is not a
// skill folder is refused.
func (s *Store) readExtras(id string, version int64) ([]NamedSkill, error) {
	base := id + "/v" + fmt.Sprint(version) + "/skills"
	fi, err := s.root.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("skills is not a folder")
	}
	d, err := s.root.Open(base)
	if err != nil {
		return nil, err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	sort.Strings(names)
	var out []NamedSkill
	for _, n := range names {
		if !extraSkillRE.MatchString(n) {
			return nil, fmt.Errorf("%s is not a skill name", n)
		}
		content, err := s.readFile(base + "/" + n + "/SKILL.md")
		if err != nil {
			return nil, err
		}
		out = append(out, NamedSkill{Name: n, Content: content})
	}
	return out, nil
}

// FirstPromptSkills is FirstPrompt with each extra skill after SKILL.md, under its name. With no extra
// skill it is FirstPrompt, unchanged.
func FirstPromptSkills(agent, skill []byte, extras []NamedSkill) string {
	text := FirstPrompt(agent, skill)
	sorted := append([]NamedSkill{}, extras...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, s := range sorted {
		text += "\n<skill name=\"" + s.Name + "\">\n" + string(s.Content) + "\n</skill>\n"
	}
	return text
}
