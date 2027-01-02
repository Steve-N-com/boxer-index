package main

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/json"
 "fmt"
 "net/http"
 "sort"
 "strconv"
 "strings"
)

type manualMergeOption struct {
 Value string `json:"value"`
 Label string `json:"label"`
 Evidence []reviewEvidence `json:"evidence"`
}
type manualMergeField struct {
 Key string `json:"key"`
 Label string `json:"label"`
 Options []manualMergeOption `json:"options"`
}
type manualMergePreview struct {
 Survivor Dog `json:"survivor"`
 Donor Dog `json:"donor"`
 Fields []manualMergeField `json:"fields"`
 Children int `json:"children"`
 SurvivorRoot bool `json:"survivor_root"`
 DonorRoot bool `json:"donor_root"`
 Blocked string `json:"blocked,omitempty"`
 SurvivorRaw json.RawMessage `json:"survivor_raw"`
 DonorRaw json.RawMessage `json:"donor_raw"`
 Token string `json:"token"`
}

func (f *manualMergeField) add(value,label string,evidence reviewEvidence){
 if value==""{return}
 for i:=range f.Options{
  if f.Options[i].Value==value{
   f.Options[i].Evidence=append(f.Options[i].Evidence,evidence)
   return
  }
 }
 f.Options=append(f.Options,manualMergeOption{value,label,[]reviewEvidence{evidence}})
}
func mergeParentID(d Dog,key string)*int64{
 if key=="sire"{return d.SireID}
 return d.DamID
}

// Preview uses linked canonical parents and all valid stored scalar observations.
// An unlinked parent report is retained as raw evidence, not used to invent a link.
func prepareManualMerge(ctx context.Context,q querier,id,other int64)(manualMergePreview,error){
 p:=manualMergePreview{Fields:[]manualMergeField{}}
 var e error
 p.Survivor,e=dogByID(ctx,q,id);if e!=nil{return p,e}
 p.Donor,e=dogByID(ctx,q,other);if e!=nil{return p,e}
 p.Blocked,e=mergeReferenceBlock(ctx,q,p.Survivor,p.Donor);if e!=nil{return p,e}
 e=q.QueryRowContext(ctx,`SELECT
 (SELECT count(*) FROM dogs WHERE sire_id IN ($1,$2) OR dam_id IN ($1,$2)),
 EXISTS(SELECT 1 FROM roots WHERE dog_id=$1), EXISTS(SELECT 1 FROM roots WHERE dog_id=$2)`,id,other).Scan(&p.Children,&p.SurvivorRoot,&p.DonorRoot)
 if e!=nil{return p,e}
 if p.DonorRoot && p.SurvivorRoot{p.Blocked="Both dogs are independent indexing roots. Their separate schedules and tasks cannot be combined safely."}
 p.SurvivorRaw,e=indexedReviewRaw(ctx,q,p.Survivor,Dog{});if e!=nil{return p,e}
 p.DonorRaw,e=indexedReviewRaw(ctx,q,p.Donor,Dog{});if e!=nil{return p,e}
 for _,f:=range []manualMergeField{{Key:"name",Label:"Name"},{Key:"dob",Label:"Date of birth"},{Key:"sex",Label:"Sex"},{Key:"colour",Label:"Colour"},{Key:"sire",Label:"Sire (father)"},{Key:"dam",Label:"Dam (mother)"}}{
  for _,d:=range []Dog{p.Survivor,p.Donor}{
   ev:=reviewEvidence{Source:fmt.Sprintf("Indexed dog #%d",d.ID),Value:d.Name}
   if f.Key=="sire"||f.Key=="dam"{
    if parent:=mergeParentID(d,f.Key);parent!=nil{
     dog,e:=dogByID(ctx,q,*parent);if e!=nil{return p,e}
     f.add(strconv.FormatInt(*parent,10),describeDog(dog),ev)
    }
   }else{v:=fieldValue(d,f.Key);f.add(v,v,ev)}
  }
  p.Fields=append(p.Fields,f)
 }
 // Only stored registrations already owned by these dogs can become canonical.
 // Collapse compatible aliases into a single option, preserving all of them.
 registries:=map[string]*manualMergeField{}
 for _,d:=range []Dog{p.Survivor,p.Donor}{
  for _,r:=range d.Registrations{
   key:=normalize(r.Registry)
   f:=registries[key];if f==nil{f=&manualMergeField{Key:"registration:"+key,Label:"Registration ("+strings.ToUpper(key)+")"};registries[key]=f}
   value:=r.Registration
   for _,o:=range f.Options{if sameRegistrationNumber(key,o.Value,value){value=o.Value;break}}
   f.add(value,value,reviewEvidence{Source:fmt.Sprintf("Indexed dog #%d",d.ID),Value:r.Registration})
  }
 }
 keys:=make([]string,0,len(registries));for key:=range registries{keys=append(keys,key)};sort.Strings(keys)
 for _,key:=range keys{p.Fields=append(p.Fields,*registries[key])}
 // Close the query before issuing further evidence queries on the transaction.
 type observation struct{source,id string; record Record}
 observations:=[]observation{}
 rows,e:=q.QueryContext(ctx,"SELECT source,source_id,payload FROM observations WHERE dog_id IN ($1,$2) ORDER BY source,source_id",id,other)
 if e!=nil{return p,e}
 for rows.Next(){
  var o observation;var raw []byte
  if e=rows.Scan(&o.source,&o.id,&raw);e!=nil{rows.Close();return p,e}
  if json.Unmarshal(raw,&o.record)==nil&&validRef(o.record.Ref)==nil&&len(o.record.Colour)<=150{observations=append(observations,o)}
 }
 e=rows.Err();rows.Close();if e!=nil{return p,e}
 for _,o:=range observations{
  ev,e:=evidenceFor(ctx,q,o.source,o.id,o.record);if e!=nil{return p,e}
  for i:=range p.Fields{
   f:=&p.Fields[i]
   if strings.HasPrefix(f.Key,"registration:"){
    registry:=strings.TrimPrefix(f.Key,"registration:")
    if normalize(o.record.Registry)==registry{for _,opt:=range f.Options{if sameRegistrationNumber(registry,opt.Value,o.record.Registration){evidence:=ev;evidence.Value=o.record.Registration;f.add(opt.Value,opt.Label,evidence);break}}}
   }else if f.Key=="sire"||f.Key=="dam"{
    ref:=o.record.Sire;if f.Key=="dam"{ref=o.record.Dam};if ref==nil||validRef(*ref)!=nil{continue}
    // Attach source evidence only when the parent has an exact known identity.
    owners,e:=identityOwners(ctx,q,o.source,*ref);if e!=nil{return p,e}
    if len(owners)==1{for _,opt:=range f.Options{pid,_:=strconv.ParseInt(opt.Value,10,64);if owners[pid]{evidence:=ev;evidence.Value=describeRef(*ref);f.add(opt.Value,opt.Label,evidence);break}}}
   }else{
    value:=recordValue(o.record,f.Key);evidence:=ev;evidence.Value=value;f.add(value,value,evidence)
   }
  }
 }
 p.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes(p)))
 return p,nil
}

// Never trust values supplied by the browser: only choices from this exact
// preview are accepted. Missing values are filled automatically.
func chooseManualMerge(p manualMergePreview,choices map[string]string)(Dog,error){
 d:=p.Survivor
 d.Registrations=[]Ref{}
 seen:=map[string]bool{}
 for _,f:=range p.Fields{
  value,supplied:=choices[f.Key];seen[f.Key]=true
  if len(f.Options)==0{if supplied&&value!=""{return d,fmt.Errorf("No available value for %s",f.Label)};continue}
  if !supplied&&len(f.Options)==1{value=f.Options[0].Value}
  valid:=false;for _,option:=range f.Options{if option.Value==value{valid=true;break}}
  if !valid{return d,fmt.Errorf("Choose an available value for %s",f.Label)}
  switch f.Key{
  case "name":d.Name=value
  case "dob":d.DOB=value
  case "sex":d.Sex=value
  case "colour":d.Colour=value
  case "sire","dam":
   id,e:=strconv.ParseInt(value,10,64);if e!=nil{return d,e}
   if f.Key=="sire"{d.SireID=&id}else{d.DamID=&id}
  default:
   registry:=strings.TrimPrefix(f.Key,"registration:")
   for _,dog:=range []Dog{p.Survivor,p.Donor}{
    for _,r:=range dog.Registrations{
     if normalize(r.Registry)!=registry||!sameRegistrationNumber(registry,value,r.Registration){continue}
     found:=false;for _,existing:=range d.Registrations{if registrationKey(existing)==registrationKey(r){found=true;break}}
     if !found{d.Registrations=append(d.Registrations,r)}
    }
   }
  }
 }
 for k:=range choices{if !seen[k]{return d,fmt.Errorf("Unknown field %s",k)}}
 return d,nil
}

func validateManualMerge(ctx context.Context,q querier,d Dog,other int64)(string,error){
 if d.SireID!=nil&&d.DamID!=nil&&*d.SireID==*d.DamID{return "The same dog cannot be both parents.",nil}
 for _,p:=range []struct{id *int64;sex,role string}{{d.SireID,"M","sire"},{d.DamID,"F","dam"}}{
  if p.id==nil{continue}
  if *p.id==d.ID||*p.id==other{return "A dog cannot be its own parent.",nil}
  parent,e:=dogByID(ctx,q,*p.id);if e!=nil{return "",e}
  if parent.Sex!=""&&parent.Sex!=p.sex{return "The selected "+p.role+" has an incompatible sex.",nil}
  if d.DOB!=""&&parent.DOB!=""&&parent.DOB>=d.DOB{return "The selected "+p.role+" must be older than the merged dog.",nil}
 }
 var wrongDate,asSire,asDam bool
 e:=q.QueryRowContext(ctx,`SELECT
 EXISTS(SELECT 1 FROM dogs WHERE (sire_id IN ($1,$2) OR dam_id IN ($1,$2)) AND dob<=NULLIF($3,'')::date),
 EXISTS(SELECT 1 FROM dogs WHERE sire_id IN ($1,$2)),
 EXISTS(SELECT 1 FROM dogs WHERE dam_id IN ($1,$2))`,d.ID,other,d.DOB).Scan(&wrongDate,&asSire,&asDam)
 if e!=nil{return "",e}
 if wrongDate{return "The selected birth date is not earlier than every known offspring's birth date.",nil}
 if asSire&&asDam||asSire&&d.Sex=="F"||asDam&&d.Sex=="M"{return "The selected sex is incompatible with the existing offspring's parent roles.",nil}
 return "",nil
}

func applyManualMerge(ctx context.Context,tx *sql.Tx,p manualMergePreview,d Dog)error{
 // A resolved audit conflict keeps the decision and original evidence; the
 // shared consolidation also stores both original canonical dog snapshots.
 var conflictID int64
 payload:=map[string]any{"survivor":p.SurvivorRaw,"donor":p.DonorRaw,"selected":d}
 e:=tx.QueryRowContext(ctx,`INSERT INTO conflicts(dog_id,source,source_id,reason,payload,resolved,resolution,resolved_at)
 VALUES($1,'manual-merge',$2,'manual dog merge',$3,true,'manual merge',now()) RETURNING id`,d.ID,strconv.FormatInt(p.Donor.ID,10),string(jsonBytes(payload))).Scan(&conflictID)
 if e!=nil{return e}
 if e=consolidateDogs(ctx,tx,p.Survivor,p.Donor,conflictID,d);e!=nil{return e}
 keep:=map[string]bool{}
 for _,r:=range d.Registrations{keep[registrationKey(r)]=true}
 for _,dog:=range []Dog{p.Survivor,p.Donor}{for _,r:=range dog.Registrations{
  if !keep[registrationKey(r)]{
   if _,e=tx.ExecContext(ctx,"DELETE FROM registrations WHERE dog_id=$1 AND registry=$2 AND number=$3",d.ID,r.Registry,r.Registration);e!=nil{return e}
  }
 }}
 // Record reviewed scalar/parent alternatives so the same discrepancy does
 // not repeatedly reappear as a new value conflict.
 for _,f:=range p.Fields{
  if len(f.Options)<2{continue}
  field:=f.Key;selected:=fieldValue(d,field);ref:=Ref{}
  if field=="sire"||field=="dam"{if id:=mergeParentID(d,field);id!=nil{selected=strconv.FormatInt(*id,10)}}else if strings.HasPrefix(field,"registration:"){
   ref.Registry=strings.TrimPrefix(field,"registration:");field="registration"
   for _,r:=range d.Registrations{if r.Registry==ref.Registry{selected=r.Registration;break}}
  }
  for _,opt:=range f.Options{
   accepted,rejected:=decisionValue(field,selected,ref),decisionValue(field,opt.Value,ref)
   if accepted==""||rejected==""||accepted==rejected{continue}
   if _,e=tx.ExecContext(ctx,"INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",d.ID,decisionField(field,ref),accepted,rejected);e!=nil{return e}
  }
 }
 return nil
}

func (a App) manualDogMerge(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 other,e:=strconv.ParseInt(r.PathValue("other"),10,64)
 if e!=nil||other<1||other==id{problem(w,400,"Choose two different indexed dogs.");return}
 ctx:=r.Context()
 var in struct{Token string `json:"token"`; Choices map[string]string `json:"choices"`}
 submit:=r.Method=="POST"
 if submit&&!decode(w,r,&in){return}
 options:=&sql.TxOptions{ReadOnly:true,Isolation:sql.LevelRepeatableRead}
 if submit{options=nil}
 tx,e:=a.DB.BeginTx(ctx,options);if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 if submit{
  if e=lock(ctx,tx);e!=nil{a.fail(w,e);return}
  if e=lockDogMergeJobs(ctx,tx,id,other);e!=nil{a.fail(w,e);return}
 }
 p,e:=prepareManualMerge(ctx,tx,id,other);if e!=nil{a.fail(w,e);return}
 if !submit{writeJSON(w,200,p);return}
 if p.Token!=in.Token{problem(w,409,"The dogs or their evidence changed. Refresh the merge preview.");return}
 if p.Blocked!=""{problem(w,409,p.Blocked);return}
 d,e:=chooseManualMerge(p,in.Choices);if e!=nil{problem(w,400,e.Error());return}
 reason,e:=validateManualMerge(ctx,tx,d,other);if e!=nil{a.fail(w,e);return}
 if reason!=""{problem(w,409,reason+" No changes were saved.");return}
 if e=applyManualMerge(ctx,tx,p,d);e!=nil{a.fail(w,e);return}
 if e=tx.Commit();e!=nil{a.fail(w,e);return}
 logger(ctx).Info("manual dog merge","dog_id",id,"absorbed_dog_id",other,"offspring",p.Children)
 writeJSON(w,200,map[string]any{"dog_id":id,"offspring":p.Children})
}
