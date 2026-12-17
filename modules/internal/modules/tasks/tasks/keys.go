package tasks

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
)

// taskKeyAlphabet drops 0/1/o/l/i so a key stays unambiguous when it is read
// aloud or copied by hand. 31 symbols over keySuffixLength positions give
// 923521 keys per queue, which is why generation can rely on the task_key
// UNIQUE constraint instead of a counter.
const taskKeyAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"

const keySuffixLength = 4

// newTaskKeySuffix returns a random lowercase suffix for a task key.
func newTaskKeySuffix() (string, error) {
	buf := make([]byte, keySuffixLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, keySuffixLength)
	for i, b := range buf {
		out[i] = taskKeyAlphabet[int(b)%len(taskKeyAlphabet)]
	}
	return string(out), nil
}

// NormalizeKey puts a key into its canonical form: an uppercase queue prefix
// and a lowercase random suffix. Keys reach the daemon from CLIs, branch names
// and pasted text, so lookup normalizes the spelling. A key without a
// separator is only trimmed and uppercased.
func NormalizeKey(key string) string {
	key = strings.TrimSpace(key)
	prefix, suffix, ok := strings.Cut(key, "-")
	if !ok {
		return strings.ToUpper(key)
	}
	return strings.ToUpper(prefix) + "-" + strings.ToLower(suffix)
}

// reserveTaskKey returns a key for the queue that no task and no alias uses.
// Collisions are rare enough that a bounded retry is the whole mechanism; a
// queue that cannot produce a free key is far past the point where a longer
// suffix, not another attempt, is the answer.
func reserveTaskKey(ctx context.Context, q queryer, queue string) (string, error) {
	for attempt := 0; attempt < 10; attempt++ {
		suffix, err := newTaskKeySuffix()
		if err != nil {
			return "", err
		}
		key := queue + "-" + suffix
		var taken int
		if err := q.QueryRowContext(ctx, `
			SELECT (SELECT COUNT(*) FROM tasks WHERE task_key = ?)
			     + (SELECT COUNT(*) FROM task_key_aliases WHERE old_key = ?)`,
			key, key).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return key, nil
		}
	}
	return "", fmt.Errorf("tasks: no free key for queue %s after 10 attempts", queue)
}
