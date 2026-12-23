// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"strings"
	"testing"
)

func replaceWith(text string, authors []nameNumber, others ...string) string {
	return newReplacer(authors, others).replace(text)
}

func TestNamesAreReplacedByTheNumberOfTheAuthorOrTheNextFreeOne(t *testing.T) {
	authors := []nameNumber{{"Alpha", 1}, {"Bravo", 2}}
	got := replaceWith("alpha told BRAVO to ask Charlie and Delta, then charlie again", authors, "Charlie", "Delta")
	if got != "@1 told @2 to ask @3 and @4, then @3 again" {
		t.Fatalf("%q", got)
	}
}

func TestNamesWithExpressionCharactersAreData(t *testing.T) {
	names := []string{"a.b", "x*", "(?i)bob", "[TAG]Cy", `\d+`, "w+w", "^root$", "a|b", "q.*"}
	text := "a.b and axb, x* and xxxx, (?i)bob, [TAG]Cy, \\d+ and 123, w+w and wwww, ^root$ and root, a|b, q.*"
	got := replaceWith(text, nil, names...)
	want := "@1 and axb, @2 and xxxx, @3, @4, @5 and 123, @6 and wwww, @7 and root, @8, @9"
	if got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
	// a name without a letter or a digit says nothing and is left alone (it would eat every dot of the text)
	if got := replaceWith("hello world. (ok) [x] a.*b", nil, ".*", ".", "(", "["); got != "hello world. (ok) [x] a.*b" {
		t.Fatalf("%q", got)
	}
}

func TestANameThatIsPartOfAWordStays(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Bobby and Bob", "Bobby and @1"},
		{"bobcat, bob.", "bobcat, @1."},
		{"xBob Bobx Bob_ _Bob", "xBob Bobx Bob_ _Bob"},
		{"Bob's bob-bob", "@1's @1-@1"},
		{"Bob2 and 2Bob", "Bob2 and 2Bob"},
		{"Ünsal and Ünsalx", "@1 and Ünsalx"},
	} {
		if got := replaceWith(c.in, nil, "Bob", "ünsal"); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	// a name that begins or ends with a sign needs no boundary on that side
	if got := replaceWith("hi [TAG]Bob!", nil, "[TAG]Bob"); got != "hi @1!" {
		t.Fatalf("%q", got)
	}
}

func TestShortNamesMatchExactlyOnly(t *testing.T) {
	// two characters or fewer: only where the case is the same, so "Al" does not eat "al" in a sentence
	if got := replaceWith("Al said al is here, AL too", nil, "Al"); got != "@1 said al is here, AL too" {
		t.Fatalf("%q", got)
	}
	if got := replaceWith("Bob, BOB and bob", nil, "Bob"); got != "@1, @1 and @1" {
		t.Fatalf("three characters fold: %q", got)
	}
	if got := replaceWith("x marks, X marks", nil, "x"); got != "@1 marks, X marks" {
		t.Fatalf("%q", got)
	}
}

func TestOverlappingNamesTheLongestWinsAndAReplacementIsNotReplaced(t *testing.T) {
	// "Bo Peep" before "Bo"; the text "@1" that a replacement made is never a name again
	got := replaceWith("Bo Peep met Bo", nil, "Bo", "Bo Peep")
	if got != "@1 met @2" {
		t.Fatalf("%q", got)
	}
	// the number of a name that is an author is the author's, whatever the order of the others
	got = replaceWith("Ann Lee Wong and Lee Wong", []nameNumber{{"Lee Wong", 2}}, "Ann Lee")
	if got != "@3 Wong and @2" && got != "Ann @2 and @2" {
		t.Fatalf("%q", got)
	}
	// a name that is "@1" itself: the text it produces is not read again
	got = replaceWith("@1 and Zed", nil, "@1", "Zed")
	if got != "@1 and @2" {
		t.Fatalf("%q", got)
	}
	// names that fold to each other count once
	if got := replaceWith("BOB bob", nil, "Bob", "bob", "BOB"); got != "@1 @1" {
		t.Fatalf("%q", got)
	}
}

func TestReplacementCanMakeTheTextLongerAndItIsCutAfterwards(t *testing.T) {
	long := strings.Repeat("ab ", 1500) // 4500 characters, over the limit
	r := cutRunes(replaceWith(long, nil, "ab"), maxText)
	if n := len([]rune(r)); n != maxText {
		t.Fatalf("%d characters", n)
	}
	if cutRunes("short", maxText) != "short" {
		t.Fatal("a short text changed")
	}
	// multi-byte characters are counted as characters
	if got := cutRunes(strings.Repeat("ü", 5000), maxText); len([]rune(got)) != maxText {
		t.Fatal("not cut by characters")
	}
}
