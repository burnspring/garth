package gitsvc

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The org policy's baseline lives in one folder of the policy project:
//
//	policy/base/SYSTEM.md            appended to every session's system prompt
//	policy/base/skills/<name>/...    skills, each with a SKILL.md
//	policy/base/prompts/<name>.md    slash commands
//
// Every part is optional. It is read at a commit, so a session gets exactly
// what was merged when it was made.
const (
	PolicyRoot = "policy/"
	PolicyBase = "policy/base/"
	// MaxPolicySystem caps SYSTEM.md; MaxPolicyBytes and MaxPolicyFiles the
	// whole baseline, which travels to every sandbox in its init.
	MaxPolicySystem = 64 << 10
	MaxPolicyBytes  = 2 << 20
	MaxPolicyFiles  = 300
)

// PolicyFile is one file of the baseline, its path relative to policy/base/.
// Data is sent as base64 in JSON, so images and fonts travel too.
type PolicyFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

// Policy is the baseline at one commit.
type Policy struct {
	Commit    string       `json:"commit"`
	System    string       `json:"system"`     // SYSTEM.md, or ""
	Files     []PolicyFile `json:"files"`      // skills/… and prompts/…
	Skills    []string     `json:"skills"`     // the skill names, sorted
	SkillDirs []string     `json:"skill_dirs"` // their folders under skills/, in the same order
	Prompts   []string     `json:"prompts"`    // the command names, sorted
	Bytes     int64        `json:"bytes"`      // everything, SYSTEM.md included
}

// PolicyError is what makes a baseline unusable, in words for the person
// who merged it.
type PolicyError struct{ Msg string }

func (e *PolicyError) Error() string { return e.Msg }

func policyErr(format string, a ...any) error { return &PolicyError{fmt.Sprintf(format, a...)} }

var (
	skillName   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	piSkillName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	// A skill may carry a logo or a font, not a binary to run.
	assetExt = map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".avif": true,
		".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	}
)

// Builtins are the skills and slash commands the sandbox image already has;
// the baseline may not take one's name.
type Builtins struct {
	Skills, Prompts []string
}

// PolicyAt reads and checks the baseline at commit. A commit without
// policy/base/ has an empty baseline, which is valid.
func (s *Service) PolicyAt(ctx context.Context, id, commit string, builtin Builtins) (Policy, error) {
	p := Policy{Commit: commit, Files: []PolicyFile{}, Skills: []string{}, SkillDirs: []string{}, Prompts: []string{}}
	if !isHash(commit) {
		return p, ErrBadRef
	}
	out, err := run(ctx, s.path(id), nil, "ls-tree", "-r", "-l", "-z", commit, "--", PolicyBase)
	if err != nil {
		return p, err
	}
	type entry struct {
		mode, typ, obj, path string
		size                 int64
	}
	var entries []entry
	for _, rec := range strings.Split(strings.Trim(out, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		meta, file, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return p, fmt.Errorf("ls-tree: unexpected line %q", rec)
		}
		size, _ := strconv.ParseInt(f[3], 10, 64)
		entries = append(entries, entry{f[0], f[1], f[2], file, size})
	}
	if len(entries) > MaxPolicyFiles {
		return p, policyErr("the baseline has %d files; it may have at most %d", len(entries), MaxPolicyFiles)
	}
	skills := map[string]bool{}
	skillMD := map[string][]byte{}
	for _, e := range entries {
		rel := strings.TrimPrefix(e.path, PolicyBase)
		if e.typ != "blob" || e.mode == "120000" {
			return p, policyErr("%s: the baseline holds files only, not links or submodules", e.path)
		}
		p.Bytes += e.size
		if p.Bytes > MaxPolicyBytes {
			return p, policyErr("the baseline is over %d MB; keep large files out of it", MaxPolicyBytes>>20)
		}
		data, err := catBlob(ctx, s.path(id), e.obj)
		if err != nil {
			return p, err
		}
		binary := IsBinary(data) || !utf8.Valid(data)
		if binary && !assetExt[strings.ToLower(path.Ext(rel))] {
			return p, policyErr("%s: only text, image and font files can be in the baseline", e.path)
		}
		switch first, rest, _ := strings.Cut(rel, "/"); {
		case rel == "SYSTEM.md":
			if binary {
				return p, policyErr("%s: must be text", e.path)
			}
			if e.size > MaxPolicySystem {
				return p, policyErr("%s is %d KB; it may be at most %d KB", e.path, e.size>>10, MaxPolicySystem>>10)
			}
			p.System = string(data)
			continue
		case first == "skills" && strings.Contains(rest, "/"):
			name, inner, _ := strings.Cut(rest, "/")
			if !skillName.MatchString(name) {
				return p, policyErr("%s: a skill's folder name is lowercase letters, digits, '.', '_' or '-'", e.path)
			}
			skills[name] = true
			if inner == "SKILL.md" {
				skillMD[name] = data
			}
		case first == "prompts" && !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".md") && !binary:
			p.Prompts = append(p.Prompts, strings.TrimSuffix(rest, ".md"))
		default:
			return p, policyErr("%s: the baseline holds SYSTEM.md, skills/<name>/ and prompts/<name>.md only", e.path)
		}
		p.Files = append(p.Files, PolicyFile{Path: rel, Data: data})
	}
	// Pi names a skill by its SKILL.md frontmatter (the folder when it has
	// no name), skips one without a description, and keeps the first of two
	// with the same name: each is checked here so none is lost unseen.
	dirs := make([]string, 0, len(skills))
	for d := range skills {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	seen := map[string]string{}
	for _, dir := range dirs {
		md, ok := skillMD[dir]
		if !ok {
			return p, policyErr("%sskills/%s/ has no SKILL.md", PolicyBase, dir)
		}
		fm := frontmatter(string(md))
		name := fm["name"]
		if name == "" {
			name = dir
		}
		file := PolicyBase + "skills/" + dir + "/SKILL.md"
		if !piSkillName.MatchString(name) || strings.Contains(name, "--") {
			return p, policyErr("%s: the skill's name %q must be lowercase letters, digits and single hyphens, at most 64", file, name)
		}
		if fm["description"] == "" {
			return p, policyErr("%s: a skill needs a description in its frontmatter, or the agent never loads it", file)
		}
		if other, dup := seen[name]; dup {
			return p, policyErr("%s: skills/%s/ is already called %q", file, other, name)
		}
		seen[name] = dir
		for _, b := range builtin.Skills {
			if name == b {
				return p, policyErr("%s: %q is a built-in skill; give the org's another name", file, name)
			}
		}
		p.Skills = append(p.Skills, name)
		p.SkillDirs = append(p.SkillDirs, dir)
	}
	for _, name := range p.Prompts {
		for _, b := range builtin.Prompts {
			if name == b {
				return p, policyErr("%sprompts/%s.md: /%s is a built-in command; give the org's another name", PolicyBase, name, name)
			}
		}
	}
	sort.Strings(p.Prompts)
	return p, nil
}

// catBlob is a blob's bytes, binary or not.
func catBlob(ctx context.Context, dir, obj string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "cat-file", "blob", obj)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// TouchesPolicy says whether instruction changes include the policy folder.
func TouchesPolicy(cs []InstructionChange) bool {
	for _, c := range cs {
		if strings.HasPrefix(c.Path, PolicyRoot) {
			return true
		}
	}
	return false
}

// PolicyChange is the last commit at or before commit that changed the
// baseline: who and when, for the admin page.
type PolicyChange struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	When    string `json:"when"` // RFC 3339
	Subject string `json:"subject"`
}

func (s *Service) LastPolicyChange(ctx context.Context, id, commit string) (PolicyChange, error) {
	if !isHash(commit) {
		return PolicyChange{}, ErrBadRef
	}
	out, err := run(ctx, s.path(id), nil, "log", "-1", "--format=%H%x1f%an%x1f%cI%x1f%s", commit, "--", PolicyBase)
	if err != nil || out == "" {
		return PolicyChange{}, err
	}
	f := strings.SplitN(out, "\x1f", 4)
	if len(f) != 4 {
		return PolicyChange{}, fmt.Errorf("log: unexpected %q", out)
	}
	return PolicyChange{f[0], f[1], f[2], f[3]}, nil
}

// frontmatter is the simple "key: value" lines between a leading pair of
// --- lines, quotes taken off; enough for a skill's name and description.
func frontmatter(md string) map[string]string {
	out := map[string]string{}
	md = strings.TrimPrefix(md, "\ufeff")
	rest, ok := strings.CutPrefix(strings.ReplaceAll(md, "\r\n", "\n"), "---\n")
	if !ok {
		return out
	}
	block, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return out
	}
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}
