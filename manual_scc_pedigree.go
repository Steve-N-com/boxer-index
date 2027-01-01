package main

import (
 "fmt"
 "math/bits"
 "strings"
)

// Position is the Ahnentafel number: 1 is the selected dog, 2n its
// sire, 2n+1 its dam. Keep empty slots until the entire chart is verified.
type manualAncestor struct {
 Position int `json:"position"`
 Ref Ref `json:"dog"`
}

func manualSCCChartStart(line string) bool {
 s:=strings.ToLower(line)
 return strings.Contains(s,"générations") && (strings.Contains(s,"3 générations") || strings.Contains(s,"5 générations"))
}

func manualSCCSection(line string) bool {
 s:=strings.ToLower(line)
 return manualSCCChartStart(line) || strings.HasPrefix(s,"descendance") || strings.HasPrefix(s,"bilan de santé des descendants")
}

// The LOF Select clipboard repeats each name (visible text and collateral
// or accessibility label). Metadata is between those two occurrences. A
// missing ancestor is a pair of explicit placeholders, never a skipped slot.
func manualSCCChart(text string, rec *Record) ([]manualAncestor,string,error) {
 lines:=manualLines(text)
 start:=-1
 for i,line:=range lines {
  if manualSCCChartStart(line) { start=i+1;break }
 }
 if start<0{return nil,"",nil}
 for start<len(lines)&&(manualSCCChartStart(lines[start])||strings.EqualFold(lines[start],"TÉLÉCHARGER LE PDF")){start++}
 entries:=[]manualAncestor{}
 slots:=map[int]Ref{}
 i:=start
 consumed:=0
 issue:=""
 for pos:=2;pos<=63;pos++ {
  if i>=len(lines){break}
  name:=lines[i]
  // The repeated kennel/footer label is not an ancestor slot.
  if strings.EqualFold(name,"EN SAVOIR PLUS")||strings.HasPrefix(strings.ToLower(name),"aide à l’élevage"){break}
  if i+2<len(lines)&&strings.EqualFold(name,lines[i+1])&&!strings.EqualFold(name,"Aucune information disponible."){
   footer:=false
   if strings.EqualFold(lines[i+2],"EN SAVOIR PLUS"){footer=true}
   if i+3<len(lines)&&strings.EqualFold(lines[i+3],"EN SAVOIR PLUS")&&lines[i+2][0]>='0'&&lines[i+2][0]<='9'{footer=true}
   if footer{break}
  }
  unknown:=strings.EqualFold(name,"Aucune information disponible.")
  ref:=Ref{Name:name,Sex:"M"}
  if pos%2==1{ref.Sex="F"}
  j:=i+1
  closed:=false
  for ;j<len(lines)&&j<=i+6;j++ {
   line:=lines[j]
   duplicate:=strings.TrimSpace(strings.TrimPrefix(line,"Afficher les collatéraux"))
   if strings.EqualFold(name,duplicate){closed=true;break}
   lower:=strings.ToLower(line)
   switch {
   case strings.HasPrefix(lower,"lof :") || strings.HasPrefix(lower,"lof:"):
    _,value,_:=strings.Cut(line,":")
    sccRegistration(&ref,strings.TrimSpace(value))
   case strings.HasPrefix(lower,"id :")||strings.HasPrefix(lower,"id:"):
    // Chip numbers are not profile IDs and are intentionally not retained.
   case strings.HasPrefix(lower,"fau.")||strings.HasPrefix(lower,"bri.")||strings.HasPrefix(lower,"pbl.")||strings.EqualFold(line,"Fauve")||strings.EqualFold(line,"Bringé"):
    // Colour abbreviations in the chart are not registry identities.
   default:
    j=len(lines) // fail closed: do not infer missing positions
   }
  }
  if !closed {
   // Stop at the first unreadable slot; do not shift subsequent names
   // into earlier positions or guess the missing relationship.
   issue=fmt.Sprintf("The pedigree chart could not be read at ancestor slot %d (generation %d).",pos,manualAncestorDepth(pos))
   break
  }
  if !unknown {
   if err:=validRef(ref);err!=nil{
    issue=fmt.Sprintf("The pedigree chart contains an invalid ancestor at slot %d.",pos)
    break
   }
  }
  i=j+1
  consumed++
  if unknown {continue}
  if pos==2||pos==3 {
   parent:=rec.Sire
   if pos==3{parent=rec.Dam}
   if parent==nil||normalize(parent.Name)!=normalize(ref.Name)||registrationKey(*parent)!=""&&registrationKey(ref)!=""&&registrationKey(*parent)!=registrationKey(ref){
    // Do not choose between contradictory parent evidence or
    // assume the other direct slot was aligned. Keep only the profile.
    rec.Sire,rec.Dam=nil,nil
    return nil,"The pedigree chart disagrees with the explicit Père/Mère profile labels. The parent relationships and chart were omitted; check the copied profile.",nil
   }
   if registrationKey(ref)==""{ref.Registry,ref.Registration=parent.Registry,parent.Registration}
   ref.ID=parent.ID
  }
  slots[pos]=ref
  entries=append(entries,manualAncestor{Position:pos,Ref:ref})
 }
 // Only keep complete generations of consecutive readable slots.
 // A partially copied generation has no reliable position for its remaining
 // names. Explicit unknown placeholders count as slots, without creating dogs.
 warnings:=[]string{}
 if issue!=""{warnings=append(warnings,issue)}
 complete:=0
 for _,count:=range []int{2,6,14,30,62}{if consumed>=count{complete=count}}
 if consumed>=30&&consumed<62&&issue==""{
  warnings=append(warnings,fmt.Sprintf("The fifth generation contains %d of 32 expected slots. Only the four complete generations can be assigned safely; copy the relevant ancestor profiles to recover missing links.",consumed-30))
 }else if issue!=""||consumed!=14&&consumed!=62{
  if complete==0{
   warnings=append(warnings,"No complete generation could be read; only explicitly labelled direct parents will be imported.")
  }else{
   warnings=append(warnings,fmt.Sprintf("Only the first %d complete generations can be assigned safely; the remaining chart was omitted.",manualAncestorDepth(complete+1)))
  }
 }
 if complete==0{return nil,strings.Join(warnings," "),nil}
 for _,pos:=range []int{2,3}{
  parent:=rec.Sire;if pos==3{parent=rec.Dam}
  if _,ok:=slots[pos];!ok&&parent!=nil{return nil,"A named direct parent is missing from the chart. Only the explicitly labelled direct parents will be imported.",nil}
 }
 // Preserve position numbers but exclude disconnected branches. A named
 // ancestor behind an explicitly unknown parent cannot be attached safely.
 accepted:=map[int]bool{1:true}
 filtered:=entries[:0]
 skipped:=0
 for _,entry:=range entries{
  if entry.Position>complete+1{continue}
  if !accepted[entry.Position/2]{skipped++;continue}
  accepted[entry.Position]=true
  filtered=append(filtered,entry)
 }
 if skipped>0{warnings=append(warnings,fmt.Sprintf("%d named ancestors behind unknown parents were omitted because their relationships cannot be verified.",skipped))}
 // Only enrich the labelled direct parents once the chart is accepted.
 if ref,ok:=slots[2];ok{*rec.Sire=ref}
 if ref,ok:=slots[3];ok{*rec.Dam=ref}
 return filtered,strings.Join(warnings," "),nil
}

func manualAncestorDepth(pos int) int {return bits.Len(uint(pos))-1}
