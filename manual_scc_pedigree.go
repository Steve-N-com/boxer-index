package main

import (
 "errors"
 "fmt"
 "strings"
 "math/bits"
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
  closed,hasLOF:=false,false
  for ;j<len(lines)&&j<=i+6;j++ {
   line:=lines[j]
   duplicate:=strings.TrimSpace(strings.TrimPrefix(line,"Afficher les collatéraux"))
   if strings.EqualFold(name,duplicate){closed=true;break}
   lower:=strings.ToLower(line)
   switch {
   case strings.HasPrefix(lower,"lof :") || strings.HasPrefix(lower,"lof:"):
    hasLOF=true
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
   // An unmatched name inside a chart indicates a changed layout.
   return nil,"",errors.New("LOF Select pedigree slots are incomplete or unrecognised. Copy the complete 3- or 5-generation chart.")
  }
  i=j+1
  consumed++
  if unknown {continue}
  if pos<32&&!hasLOF{return nil,"",errors.New("LOF Select pedigree is missing a labelled ancestor slot before the fifth generation.")}
  if err:=validRef(ref);err!=nil{return nil,"",fmt.Errorf("LOF Select pedigree slot %d: %w",pos,err)}
  if pos==2||pos==3 {
   parent:=rec.Sire
   if pos==3{parent=rec.Dam}
   if parent==nil||normalize(parent.Name)!=normalize(ref.Name)||registrationKey(*parent)!=""&&registrationKey(ref)!=""&&registrationKey(*parent)!=registrationKey(ref){
    return nil,"",errors.New("LOF Select chart does not agree with the explicit Père/Mère profile labels.")
   }
   if registrationKey(ref)==""{ref.Registry,ref.Registration=parent.Registry,parent.Registration}
   ref.ID=parent.ID
   *parent=ref
  }
  slots[pos]=ref
  entries=append(entries,manualAncestor{Position:pos,Ref:ref})
 }
 // A generation may contain only unknowns, so count consumed slots,
 // not just named records.
 warning:=""
 switch {
 case consumed==14||consumed==62:
 case consumed>=30&&consumed<62:
  // The fifth generation starts at slot 32. Some real clipboard
  // copies omit cells entirely, so its remaining names cannot be
  // assigned to parents reliably. Keep the four complete generations.
  warning=fmt.Sprintf("The fifth generation contains %d of 32 expected slots. Only the four complete generations can be assigned safely; copy the relevant ancestor profiles to recover missing links.",consumed-30)
  filtered:=entries[:0]
  for _,entry:=range entries{if entry.Position<32{filtered=append(filtered,entry)}}
  entries=filtered
 default:
  return nil,"",errors.New("LOF Select pedigree must contain complete generations with explicit unknown slots.")
 }
 for _,pos:=range []int{2,3}{
  parent:=rec.Sire;if pos==3{parent=rec.Dam};if _,ok:=slots[pos];!ok&&parent!=nil{return nil,"",errors.New("LOF Select chart is missing a named direct parent.")}
 }
 for _,entry:=range entries{if entry.Position>3{if _,ok:=slots[entry.Position/2];!ok{return nil,"",errors.New("LOF Select chart contains an ancestor behind an unknown parent; cannot attach it safely.")}}}
 return entries,warning,nil
}

func manualAncestorDepth(pos int) int {return bits.Len(uint(pos))-1}
