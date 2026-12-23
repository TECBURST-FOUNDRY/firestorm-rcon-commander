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

// People are called by the name without the tag in brackets, and the tagless name is the same person.
func TestANameIsAlsoMetWithoutItsLeadingTag(t *testing.T) {
	authors := []nameNumber{{"[ABC]Bob", 1}}
	got := replaceWith("bob you are bad, [ABC]Bob too, and kevin, zoe and {X}Kevin, (Y)Zoe", authors, "{X}Kevin", "(Y)Zoe", "[T]Al", "[ABCDEF]")
	if got != "@1 you are bad, @1 too, and @2, @3 and @2, @3" {
		t.Fatalf("%q", got)
	}
	// fewer than three characters left: the tag is part of the name, and the rest is not replaced alone
	if got := replaceWith("al said hi to [T]Al", nil, "[T]Al"); got != "al said hi to @1" {
		t.Fatalf("%q", got)
	}
}

// ß is ss and the Turkish i is an i, in the name and in the text, whichever way round.
func TestSpecialLettersCompareLikeTheirPlainSpelling(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"Straße", "STRASSE is here", "@1 is here"},
		{"Strasse", "straße is here", "@1 is here"},
		{"STRASSE", "Straße!", "@1!"},
		{"İsmail", "ismail and ISMAIL", "@1 and @1"},
		{"Ismail", "İsmail and ısmail", "@1 and @1"},
		{"Strasse", "Straßen", "Straßen"}, // a longer word
		{"Stras", "Straß", "Straß"},       // never ends inside the sharp s
		{"Straße", "Strasse", "@1"},
	} {
		if got := replaceWith(c.text, nil, c.name); got != c.want {
			t.Errorf("%q in %q: got %q, want %q", c.name, c.text, got, c.want)
		}
	}
	// the text keeps its own letters around the name
	if got := replaceWith("Grüße, STRASSE und Straße", nil, "Straße"); got != "Grüße, @1 und @1" {
		t.Fatalf("%q", got)
	}
}

// Decomposed accents are a different spelling: documented, not compared.
func TestAnAccentWrittenWithACombiningMarkIsAnotherSpelling(t *testing.T) {
	if got := replaceWith("jose\u0301 and José", nil, "José"); got != "jose\u0301 and @1" {
		t.Fatalf("%q", got)
	}
}

// A name the player had before in this visit is still a name in the text, with the number of the same person.
func TestAnEarlierNameOfAPlayerIsReplacedLikeTheCurrentOne(t *testing.T) {
	r := newReplacerGroups([]authorNames{{1, nameGroup{"Alpha", "Old Alpha"}}}, []nameGroup{{"Charlie", "[C]Chuck"}})
	if got := r.replace("old alpha, alpha and Chuck and charlie"); got != "@1, @1 and @2 and @2" {
		t.Fatalf("%q", got)
	}
	// a name that belongs to an author already keeps the author's number for the whole group
	r = newReplacerGroups([]authorNames{{1, nameGroup{"Alpha"}}}, []nameGroup{{"Alpha", "Former Alpha"}})
	if got := r.replace("former alpha"); got != "@1" {
		t.Fatalf("%q", got)
	}
}
