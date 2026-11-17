package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Tag is a key administrators attach to people and groups, each with one
// value of its own ("cost-center" = "4410"). A cost-allocation key splits
// spend by its values.
type Tag struct {
	Key            string    `json:"key"`
	Description    string    `json:"description"`
	CostAllocation bool      `json:"cost_allocation"`
	CreatedBy      string    `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
	// People and Groups count what carries it; Values are the values in use.
	People int      `json:"people"`
	Groups int      `json:"groups"`
	Values []string `json:"values"`
}

// Untagged is the share of spend by people a cost-allocation key reaches
// neither directly nor through a group.
const Untagged = "Untagged"

var tagKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,39}$`)

// ValidTagKey says what is wrong with a key, or nothing.
func ValidTagKey(k string) error {
	if !tagKey.MatchString(k) {
		return fmt.Errorf("%q: a tag is 1 to 40 lowercase letters, digits, '-', '_' or '.', starting with a letter or digit", k)
	}
	return nil
}

// CleanTagValue trims a value and says what is wrong with it.
func CleanTagValue(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || len([]rune(v)) > 64 {
		return "", errors.New("a tag's value is 1 to 64 characters")
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return "", errors.New("a tag's value can't hold control characters")
	}
	if v == Untagged {
		return "", fmt.Errorf("%q is what spend with no value is called; pick another value", Untagged)
	}
	return v, nil
}

func (s *Store) Tags(ctx context.Context) ([]Tag, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.key, t.description, t.cost_allocation, t.created_by, t.created_at,
		(SELECT COUNT(*) FROM user_tags ut WHERE ut.key = t.key), (SELECT COUNT(*) FROM group_tags gt WHERE gt.key = t.key)
		FROM tags t ORDER BY t.key`)
	tags, err := collect(rows, err, func(sc scanner) (Tag, error) {
		var t Tag
		var at int64
		err := sc.Scan(&t.Key, &t.Description, &t.CostAllocation, &t.CreatedBy, &at, &t.People, &t.Groups)
		t.CreatedAt, t.Values = time.Unix(at, 0), []string{}
		return t, err
	})
	if err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT key, value FROM user_tags UNION SELECT key, value FROM group_tags ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string][]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		values[k] = append(values[k], v)
	}
	for i := range tags {
		if v := values[tags[i].Key]; v != nil {
			tags[i].Values = v
		}
	}
	return tags, rows.Err()
}

func (s *Store) CreateTag(ctx context.Context, t Tag) error {
	if err := ValidTagKey(t.Key); err != nil {
		return err
	}
	err := s.exec(ctx, `INSERT INTO tags (key, description, cost_allocation, created_by, created_at) VALUES (?, ?, ?, ?, ?)`,
		t.Key, strings.TrimSpace(t.Description), t.CostAllocation, t.CreatedBy, s.now().Unix())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("there is already a tag called %q", t.Key)
	}
	return err
}

func (s *Store) UpdateTag(ctx context.Context, key string, description *string, costAllocation *bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tags SET description = COALESCE(?, description), cost_allocation = COALESCE(?, cost_allocation) WHERE key = ?`,
		trimmedPtr(description), costAllocation, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func trimmedPtr(p *string) any {
	if p == nil {
		return nil
	}
	return strings.TrimSpace(*p)
}

// DeleteTag removes the key and every value of it, on people and groups.
func (s *Store) DeleteTag(ctx context.Context, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM user_tags WHERE key = ?`, `DELETE FROM group_tags WHERE key = ?`} {
		if _, err := tx.ExecContext(ctx, q, key); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE key = ?`, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) tagsOf(ctx context.Context, table, col string, id any) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM `+table+` WHERE `+col+` = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// setTags replaces an owner's tags. Every key must exist; values are cleaned.
func (s *Store) setTags(ctx context.Context, table, col string, id any, tags map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+col+` = ?`, id); err != nil {
		return err
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, err := CleanTagValue(tags[k])
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tags WHERE key = ?)`, k).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("there is no tag called %q; an administrator adds it under Admin → Tags first", k)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (`+col+`, key, value) VALUES (?, ?, ?)`, id, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UserTags(ctx context.Context, userID int64) (map[string]string, error) {
	return s.tagsOf(ctx, "user_tags", "user_id", userID)
}

func (s *Store) SetUserTags(ctx context.Context, userID int64, tags map[string]string) error {
	return s.setTags(ctx, "user_tags", "user_id", userID, tags)
}

func (s *Store) GroupTags(ctx context.Context, groupID string) (map[string]string, error) {
	return s.tagsOf(ctx, "group_tags", "group_id", groupID)
}

func (s *Store) SetGroupTags(ctx context.Context, groupID string, tags map[string]string) error {
	return s.setTags(ctx, "group_tags", "group_id", groupID, tags)
}

// TagShares is how a person's spend divides between the values of one key:
// all to their own value; otherwise equally between the different values of
// their groups; otherwise to Everyone's value, which acts as the default;
// otherwise all of it is Untagged. The shares add up to 1.
func (s *Store) TagShares(ctx context.Context, userID int64, key string) (map[string]float64, error) {
	var own string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM user_tags WHERE user_id = ? AND key = ?`, userID, key).Scan(&own)
	if err == nil {
		return map[string]float64{own: 1}, nil
	}
	if err := notFound(err); !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT gt.value, gt.group_id = ? FROM group_tags gt
		JOIN group_members gm ON gm.group_id = gt.group_id WHERE gm.user_id = ? AND gt.key = ?`, EveryoneGroup, userID, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values, fallback []string
	for rows.Next() {
		var v string
		var everyone bool
		if err := rows.Scan(&v, &everyone); err != nil {
			return nil, err
		}
		if everyone {
			fallback = append(fallback, v)
		} else if !contains(values, v) {
			values = append(values, v)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(values) == 0 {
		values = fallback
	}
	if len(values) == 0 {
		return map[string]float64{Untagged: 1}, nil
	}
	out := map[string]float64{}
	for _, v := range values {
		out[v] += 1 / float64(len(values))
	}
	return out, nil
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
