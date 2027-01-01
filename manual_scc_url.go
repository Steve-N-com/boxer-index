package main

import (
 "errors"
 "net/url"
 "regexp"
 "strings"

 "golang.org/x/net/html"
)

const sccWSPath = "/lofselect/chien-ws/"

var sccNumericID = regexp.MustCompile(`^[0-9]{1,15}$`)

// sccManualProfileID accepts the named and numeric profile routes for
// user-supplied pages only. Automatic searches and navigation retain their
// existing, narrower route checks.
func sccManualProfileID(raw string) string {
 if id := sccProfileID(raw, false); id != "" {
  return id
 }
 u, err := url.Parse(strings.TrimSpace(raw))
 if err != nil || u.Scheme != "https" || u.Host != "www.centrale-canine.fr" ||
  u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery ||
  u.Fragment != "" || u.RawPath != "" || !strings.HasPrefix(u.Path, sccWSPath) {
  return ""
 }
 id := strings.TrimPrefix(u.Path, sccWSPath)
 if !sccNumericID.MatchString(id) {
  return ""
 }
 return id
}

// Store the actual numeric route instead of inventing a name-based slug.
// The source identifier is not the dog's LOF registration number.
func sccManualProfileURL(id string) string {
 if sccSlug.MatchString(id) {
  return sccOrigin + sccDogPath + id
 }
 if sccNumericID.MatchString(id) {
  return sccOrigin + sccWSPath + id
 }
 return ""
}

func sccManualProfile(doc *html.Node, id string) (Record, error) {
 location := sccManualProfileURL(id)
 if location == "" {
  return Record{}, errors.New("invalid LOF Select profile link")
 }
 return sccProfileAt(doc, id, location)
}
