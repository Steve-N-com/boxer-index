package main

import (
 "crypto/sha256"
 "errors"
 "fmt"
 "regexp"
 "strconv"
 "strings"
)

var sccClipboardCount = regexp.MustCompile(`(?i)^descendance\s*(\d+)\s+portées?,\s*(\d+)\s+chiots?\b`)
var sccClipboardTableTotal = regexp.MustCompile(`^(\d+)\s*\(`)
var sccClipboardLitterDate = regexp.MustCompile(`^\d{2}/\d{2}/\d{4}$`)

type sccClipboardLitter struct {
 name string
 count int
}

// A litter partner is only identified by its name in the copied health
// table. Scope its provisional identity to the selected profile, litter
// date and name. This is not a real profile ID and cannot trigger navigation.
const sccLitterPartnerPrefix = "litter-partner:"
func sccLitterPartnerID(parentID, date, name string) string {
 return fmt.Sprintf("%s%x",sccLitterPartnerPrefix,sha256.Sum256(jsonBytes([]string{parentID,date,normalize(name)})))
}

// Read the explicitly labelled health summary, not arbitrary dates or
// names elsewhere on the page. A changed table cannot supply parent links.
func sccClipboardLitters(lines []string) (map[string][]sccClipboardLitter,error) {
 out:=map[string][]sccClipboardLitter{}
 start:=-1
 for i,line:=range lines {
  cols:=strings.Split(line,"\t")
  if len(cols)>1&&strings.EqualFold(strings.TrimSpace(cols[0]),"Date Partenaire")&&strings.EqualFold(strings.TrimSpace(cols[len(cols)-1]),"Total"){
   start=i+1;break
  }
 }
 if start<0{return out,nil}
 for i:=start;i<len(lines);i+=3 {
  if strings.HasPrefix(strings.ToLower(lines[i]),"total des descendants"){return out,nil}
  if i+2>=len(lines)||!sccClipboardLitterDate.MatchString(lines[i]){return nil,errors.New("Unrecognised litter date or row in the descendants health table.")}
  date:=sccDate(lines[i])
  name:=lines[i+1]
  cols:=strings.Split(lines[i+2],"\t")
  if date==""||validRef(Ref{Name:name})!=nil||len(cols)<2{return nil,errors.New("Invalid litter row in the descendants health table.")}
  m:=sccClipboardTableTotal.FindStringSubmatch(strings.TrimSpace(cols[len(cols)-1]))
  if len(m)!=2{return nil,errors.New("Missing litter puppy total in the descendants health table.")}
  count,e:=strconv.Atoi(m[1])
  if e!=nil||count<=0||count>10000{return nil,errors.New("Invalid litter puppy total in the descendants health table.")}
  out[date]=append(out[date],sccClipboardLitter{name:name,count:count})
 }
 return nil,errors.New("Incomplete descendants health table; no mating partners attached.")
}

// The current LOF Select clipboard contains named puppy cards followed
// by a separate health summary. Only match their exact calendar dates
// when that date identifies one litter. Never assign mates by row order,
// kennel spelling, approximate dates or arbitrary name-only matches.
func manualSCCCards(text string,parent Record)([]Sourced,[]string,error) {
 lines:=manualLines(text)
 start,end,advertised:=-1,len(lines),0
 for i,line:=range lines {
  if start<0&&strings.HasPrefix(strings.ToLower(line),"descendance"){
   start=i+1
   if m:=sccClipboardCount.FindStringSubmatch(line);len(m)==3{advertised,_=strconv.Atoi(m[2])}
   continue
  }
  if start>=0&&strings.HasPrefix(strings.ToLower(line),"bilan de santé des descendants"){end=i;break}
 }
 if start<0{return nil,nil,nil}
 cards:=[]Record{}
 seen:=map[string]bool{}
 dateCounts:=map[string]int{}
 var warnings []string
 for i:=start+1;i<end;i++ {
  lower:=strings.ToLower(lines[i])
  if !strings.HasPrefix(lower,"boxer /"){continue}
  name:=lines[i-1]
  colour:=strings.TrimSpace(strings.SplitN(lines[i],"/",2)[1])
  ref:=Ref{Name:name}
  // The card's birth and LOF labels appear before its optional health
  // results. Stop at the next card or any unrelated section.
  for j:=i+1;j<end&&j<=i+8;j++ {
   line:=lines[j]
   label,value,hasColon:=strings.Cut(line,":")
   if strings.HasPrefix(strings.ToLower(line),"né(e) le "){
    ref.DOB=sccDate(strings.TrimSpace(line[len("Né(e) le "):]))
   }else if hasColon{
    switch sccLabel(label){
    case "lof","numéro lof":sccRegistration(&ref,value)
    case "sexe":ref.Sex=sccSex(value)
    case "identifiant": // microchip is not a profile identifier; discard
    case "couleur": // use the explicit displayed breed/colour
    default: goto cardDone
    }
   }else{break}
  }
 cardDone:
  if ref.DOB==""||registrationKey(ref)==""||validRef(ref)!=nil{return nil,nil,fmt.Errorf("LOF Select puppy card for %q lacks a valid birth date or LOF number.",name)}
  ref.ID="registration:"+registrationKey(ref)
  if seen[ref.ID]{return nil,nil,errors.New("Duplicate puppy registration in copied descendants page.")}
  seen[ref.ID]=true
  if len(cards)>=1000{return nil,nil,errors.New("Too many puppy cards; copy one page at a time.")}
  if parent.DOB!=""&&ref.DOB<=parent.DOB{return nil,nil,errors.New("Puppy birth date is not later than the selected parent's birth date.")}
  cards=append(cards,Record{Ref:ref,Colour:colour,URL:parent.URL})
  dateCounts[ref.DOB]++
 }
 if len(cards)==0{return nil,nil,nil}
 if parent.Sex!="M"&&parent.Sex!="F"{return nil,nil,errors.New("The selected dog's sex is missing from the copied page and database. Select Male (sire) or Female (dam) in the manual import form, then preview again.")}
 if advertised>0&&len(cards)>advertised{return nil,nil,errors.New("More copied puppies than the advertised descendant count.")}
 if advertised>len(cards){warnings=append(warnings,fmt.Sprintf("This paste contains %d of %d advertised puppies. Copy the remaining pages before completing the task.",len(cards),advertised))}
 litters,e:=sccClipboardLitters(lines[end:])
 if e!=nil{warnings=append(warnings,e.Error());litters=nil}
 var out []Sourced
 unresolved:=map[string]bool{}
 for _,rec:=range cards{
  if registrationKey(rec.Ref)==registrationKey(parent.Ref){return nil,nil,errors.New("Selected dog cannot be its own offspring.")}
  selected:=parent.Ref
  if parent.Sex=="M"{rec.Sire=&selected}else{rec.Dam=&selected}
  candidates:=litters[rec.DOB]
  if len(candidates)==1&&dateCounts[rec.DOB]<=candidates[0].count&&normalize(candidates[0].name)!=normalize(parent.Name){
   mate:=Ref{Name:candidates[0].name,ID:sccLitterPartnerID(parent.ID,rec.DOB,candidates[0].name)}
   if parent.Sex=="M"{mate.Sex="F";rec.Dam=&mate}else{mate.Sex="M";rec.Sire=&mate}
  }else if !unresolved[rec.DOB] {
   unresolved[rec.DOB]=true
   warnings=append(warnings,fmt.Sprintf("Other parent not assigned for %d puppies born %s: no unique compatible litter in the health table.",dateCounts[rec.DOB],rec.DOB))
  }
  if e:=validateRecord(rec);e!=nil{return nil,nil,e}
  out=append(out,Sourced{Source:sccSource,Record:rec})
 }
 return out,warnings,nil
}
