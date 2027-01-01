package main

import (
	"fmt"
	"strings"
)

// LOF profiles publish a base number, optionally followed by /confirmation.
// The database historically stripped the slash. Recognize the unambiguous
// six-digit Boxer base + five-digit suffix legacy shape, but never guess
// the split of shorter compact numbers (e.g. five + five or six + four).
// Restrict suffix aliases to the shape that survives existing storage
// normalization; other LOF formats still compare by exact number.
// This is an identity compatibility check, not an exact ownership key.
func lofBase(number string) string {
	digits := func(s string) bool {
		if s == "" {
			return false
		}
		for _, c := range s {
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	n := strings.Join(strings.Fields(number), "")
	parts := strings.Split(n, "/")
	if len(parts) == 2 && digits(parts[0]) && digits(parts[1]) &&
		len(parts[0]) == 6 && len(parts[1]) == 5 {
		return parts[0]
	}
	if len(parts) != 1 || !digits(n) {
		return ""
	}
	if len(n) == 6 {
		return n
	}
	if len(n) == 11 {
		return n[:6]
	}
	return ""
}

// Preserve the full published number in registrationKey and the database,
// so distinct exact ownership remains protected. Only LOF has this relaxed
// compatibility rule; it never creates an automatic base-only identity match.
func sameRegistrationNumber(registry, a, b string) bool {
	if normalize(a) == normalize(b) {
		return true
	}
	if normalize(registry) != "lof" {
		return false
	}
	x, y := lofBase(a), lofBase(b)
	return x != "" && x == y
}

func lofAliasWarning(d Dog,r Ref)string{
	if normalize(r.Registry)!="lof"{return ""}
	for _,reg:=range d.Registrations{
		if normalize(reg.Registry)=="lof" && normalize(reg.Registration)!=normalize(r.Registration) &&
			sameRegistrationNumber("lof",reg.Registration,r.Registration){
			return fmt.Sprintf("LOF numbers %s and %s share base %s. The different reported numbers will be retained as registration aliases; verify that they describe the same dog.",reg.Registration,r.Registration,lofBase(r.Registration))
		}
	}
	return ""
}
