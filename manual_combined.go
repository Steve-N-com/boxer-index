package main

import (
 "crypto/sha256"
 "errors"
 "fmt"
 "strings"
)

func manualPagePresent(p *manualPage)bool{
 return p!=nil&&(strings.TrimSpace(p.Text)!=""||strings.TrimSpace(p.HTML)!="")
}

// Verify both clipboard fields before returning one preview. The pedigree's
// identity can verify the descendants in memory, without writing the database
// or forcing a first save. Both fields share the validated LOF Select URL.
func manualCombined(task manualQuery,d Dog,ids map[string]map[string]bool,in manualInput,allowChildren bool,maxAncestors int)(manualPreview,error){
 out:=manualPreview{Profiles:[]Record{},Children:[]Record{}}
 if task.Source!=sccSource||in.Text!=""||in.HTML!=""{return out,errors.New("Separate pedigree and descendants fields are supported for Centrale Canine only.")}
 hasPed,hasDesc:=manualPagePresent(in.Pedigree),manualPagePresent(in.Descendants)
 if !hasPed&&!hasDesc{return out,errors.New("Paste a pedigree page, a descendants page, or both.")}
 enriched:=d
 // Copy identity anchors; never mutate the caller's map or registrations.
 anchors:=make(map[string]map[string]bool,len(ids)+1)
 for source,known:=range ids{anchors[source]=known}
 anchors[sccSource]=map[string]bool{}
 for id,known:=range ids[sccSource]{anchors[sccSource][id]=known}
 var pedErr,descErr error
 if hasPed{
  p,e:=manualParse(task,d,ids,manualInput{URL:in.URL,Mode:"profile",ParentSex:in.ParentSex,ConfirmIdentity:in.ConfirmIdentity,Text:in.Pedigree.Text,HTML:in.Pedigree.HTML},false,maxAncestors)
  if errors.Is(e,errManualSexConflict){return out,e}
  if e!=nil{pedErr=e}else{
  out.Profiles,out.Ancestors,out.Warnings=p.Profiles,p.Ancestors,p.Warnings
  rec:=p.Profiles[0]
  anchors[sccSource][rec.ID]=true
  if enriched.DOB==""{enriched.DOB=rec.DOB}
  if enriched.Sex==""{enriched.Sex=rec.Sex}
  enriched.Registrations=append([]Ref(nil),d.Registrations...)
  if registrationKey(rec.Ref)!=""{enriched.Registrations=append(enriched.Registrations,rec.Ref)}
  }
 }
 if hasDesc{
  p,e:=manualParse(task,enriched,anchors,manualInput{URL:in.URL,Mode:"offspring",ParentSex:in.ParentSex,ConfirmIdentity:in.ConfirmIdentity,Text:in.Descendants.Text,HTML:in.Descendants.HTML},allowChildren,0)
  if errors.Is(e,errManualSexConflict){return out,e}
  if e!=nil{descErr=e}else{
  if len(out.Profiles)==0{out.Profiles=p.Profiles}else if len(p.Profiles)>0{
   // Do not discard contradictory summaries just because they share a URL.
   a,b:=&out.Profiles[0],p.Profiles[0]
   if normalize(a.Name)!=normalize(b.Name)||!compatible(Dog{DOB:a.DOB,Sex:a.Sex},b.Ref)||registrationKey(a.Ref)!=""&&registrationKey(b.Ref)!=""&&registrationKey(a.Ref)!=registrationKey(b.Ref){
    return out,errors.New("The two pasted pages disagree about the dog's identity.")
   }
   parentsDisagree:=false
   for _,pair:=range [][2]*Ref{{a.Sire,b.Sire},{a.Dam,b.Dam}}{
    if pair[0]!=nil&&pair[1]!=nil&&(normalize(pair[0].Name)!=normalize(pair[1].Name)||registrationKey(*pair[0])!=""&&registrationKey(*pair[1])!=""&&registrationKey(*pair[0])!=registrationKey(*pair[1])){
     parentsDisagree=true
    }
   }
   if parentsDisagree{
    // The descendants still identify the selected dog. Omit the
    // disputed pedigree entirely instead of mixing the two summaries.
    pedErr=errors.New("The two pasted pages disagree about the dog's parents.")
    out.Profiles=p.Profiles
    out.Ancestors=nil
   }else{
    if a.DOB==""{a.DOB=b.DOB};if a.Sex==""{a.Sex=b.Sex}
    if a.Colour==""{a.Colour=b.Colour}
    if registrationKey(a.Ref)==""{a.Registry,a.Registration=b.Registry,b.Registration}
   }
  }
  out.Children=p.Children
  out.Warnings=append(out.Warnings,p.Warnings...)
  }
 }
 // A failed field contributes no records or identity anchors. A valid
 // field must still pass its own normal source/identity checks.
 if len(out.Profiles)+len(out.Children)==0{
  if pedErr!=nil&&descErr!=nil{return out,fmt.Errorf("Pedigree: %v; Descendants: %v",pedErr,descErr)}
  if pedErr!=nil{return out,fmt.Errorf("Pedigree: %w",pedErr)}
  if descErr!=nil{return out,fmt.Errorf("Descendants: %w",descErr)}
 }
 if pedErr!=nil{out.SkippedSections=append(out.SkippedSections,"pedigree");out.Warnings=append(out.Warnings,fmt.Sprintf("Pedigree skipped: %v Correct this field and try again; verified descendants can still be saved.",pedErr))}
 if descErr!=nil{out.SkippedSections=append(out.SkippedSections,"descendants");out.Warnings=append(out.Warnings,fmt.Sprintf("Descendants skipped: %v Correct this field and try again; verified pedigree data can still be saved.",descErr))}
 if len(out.Profiles)+len(out.Children)+len(out.Ancestors)>1000{return out,errors.New("Too many matching records; paste fewer pages at a time.")}
 out.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{task.ID,task.JobID,task.Source,task.Direction,d,out,in.Mode,in.ParentSex,in.ConfirmIdentity,hasPed,hasDesc,allowChildren,maxAncestors,in.Finish})))
 return out,nil
}


// A rejected section cannot authorize persistence of relationships from
// the other section's summary.
func manualAcceptedDirections(p manualPreview,up,down bool)(bool,bool){
 for _,section:=range p.SkippedSections{
  if section=="pedigree"{up=false}
  if section=="descendants"{down=false}
 }
 return up,down
}
