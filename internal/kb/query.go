package kb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Query limits. A query is a few words a person or a model typed; past
// these it is something else pasted in, and the FTS expression it would
// compile to is not worth building.
const (
	maxQueryBytes = 1024
	maxQueryTerms = 32
)

// tokenizer is the FTS5 tokenizer for the pages and for queries alike.
// unicode61 folds case and, with remove_diacritics 2, accents ("Énergie"
// is "energie"); it does not segment CJK, where a run of characters is one
// token.
const tokenizer = "unicode61 remove_diacritics 2"

// QueryError is a query that cannot be searched: empty, too long, or with
// no words left. It is a usage error, not the knowledge base's answer.
type QueryError struct{ msg string }

func (e *QueryError) Error() string { return e.msg }

// stopWords are dropped from a query: on their own they match nearly every
// page. English only, as the planner's queries mostly are; a query in
// another language keeps all its words, which can only make it stricter.
var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "did": true, "do": true, "does": true, "for": true, "from": true, "how": true,
	"in": true, "is": true, "it": true, "of": true, "on": true, "or": true, "that": true,
	"the": true, "this": true, "to": true, "was": true, "what": true, "when": true,
	"where": true, "which": true, "who": true, "why": true, "with": true,
}

// minPrefixRunes is the shortest token matched as a prefix: "glacier"
// finds "glaciers". Shorter ones match whole tokens only, or "ice" would
// find "iceberg" and "ai" every "aim". FTS5 has no stemming outside
// English, so a prefix is the plural and inflection it can do.
const minPrefixRunes = 4

// ParseQuery is query's terms as the knowledge base matches them: tokenised by
// SQLite with the pages' own tokenizer, so a query and a page can never be
// split or folded differently, then stop words and repeats dropped.
func ParseQuery(ctx context.Context, query string) ([]string, error) {
	if len(query) > maxQueryBytes {
		return nil, &QueryError{fmt.Sprintf("the query is longer than %d bytes", maxQueryBytes)}
	}
	if strings.ContainsRune(query, 0) || !utf8.ValidString(query) {
		return nil, &QueryError{"the query is not valid text"}
	}
	db, err := openMemory()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return tokenize(ctx, db, query)
}

func tokenize(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	for _, s := range []string{
		"CREATE VIRTUAL TABLE temp.q USING fts5(x, tokenize='" + tokenizer + "')",
		"CREATE VIRTUAL TABLE temp.qv USING fts5vocab(temp, q, 'instance')",
	} {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return nil, err
		}
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO temp.q VALUES (?)", query); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT term FROM temp.qv ORDER BY offset")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	var terms []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		if !stopWords[t] && !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	switch {
	case len(terms) == 0:
		return nil, &QueryError{fmt.Sprintf("%q has no words to search for", query)}
	case len(terms) > maxQueryTerms:
		return nil, &QueryError{fmt.Sprintf("the query has more than %d words", maxQueryTerms)}
	}
	return terms, nil
}

// ftsTerm is t as an FTS5 query term: quoted, so no word is read as an
// operator (AND, NEAR, a column filter), and a prefix when long enough.
func ftsTerm(t string) string {
	q := `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	if utf8.RuneCountInString(t) >= minPrefixRunes {
		q += "*"
	}
	return q
}

// anyTerm is an FTS5 expression matching any of terms, in columns when
// given ("{title url}", "body").
func anyTerm(terms []string, columns string) string {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = ftsTerm(t)
	}
	expr := strings.Join(parts, " OR ")
	if columns == "" {
		return expr
	}
	return columns + " : (" + expr + ")"
}
