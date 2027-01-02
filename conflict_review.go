package main

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "net/http"
 "strings"
 "time"

 "github.com/lib/pq"
)

// A review explains source evidence and permits explicit, checked decisions.
type reviewItem struct {
 ID int64 `json:"id"`
 DogID int64 `json:"dog_id"`
 DogName string `json:"dog_name"`
 Source string `json:"source"`
 SourceID string `json:"source_id"`
 Reason string `json:"reason"`
 Payload json.RawMessage `json:"payload"`
 CurrentRaw json.RawMessage `json:"current_raw,omitempty"`
 Created time.Time `json:"created_at"`
 Field string `json:"field"`
 Explanation string `json:"explanation"`
 Current string `json:"current"`
 Incoming string `json:"incoming"`
 CurrentSources []reviewEvidence `json:"current_sources"`
 IncomingSources []reviewEvidence `json:"incoming_sources"`
 Candidates []reviewEvidence `json:"candidates"`
 CanAccept bool `json:"can_accept"`
 CanKeepSource bool `json:"can_keep_source,omitempty"`
 CanMergeDog bool `json:"can_merge_dog,omitempty"`
 MergeFrom int64 `json:"merge_from,omitempty"`
 MergeBlocked string `json:"merge_blocked,omitempty"`
 MergeWarning string `json:"merge_warning,omitempty"`
 ValueOptions []reviewValueOption `json:"value_options,omitempty"`
 Token string `json:"token"`
 currentKey string
 incomingKey string
 ref Ref
 record Record
 parentReportLocations []SourceLocation
 preserveObservation bool
}
type reviewEvidence struct {
 Source string `json:"source"`
 SourceID string `json:"source_id"`
 Value string `json:"value,omitempty"`
 URL string `json:"url,omitempty"`
 Files []string `json:"files,omitempty"`
 Candidate int `json:"candidate,omitempty"`
 CanMerge bool `json:"can_merge,omitempty"`
 CanSeparate bool `json:"can_separate,omitempty"`
 Decision string `json:"decision,omitempty"`
 TargetDogID int64 `json:"target_dog_id,omitempty"`
 MergeFrom int64 `json:"merge_from,omitempty"`
 MergeDonor *Dog `json:"merge_donor,omitempty"`
 MergeBlocked string `json:"merge_blocked,omitempty"`
 MergeWarning string `json:"merge_warning,omitempty"`
 Blocked string `json:"blocked,omitempty"`
}

const reviewCols = "id,COALESCE(dog_id,0),source,source_id,reason,payload,created_at"

func scanReview(s interface{Scan(...any) error}) (reviewItem,error) {
 var c reviewItem
 var raw []byte
 e:=s.Scan(&c.ID,&c.DogID,&c.Source,&c.SourceID,&c.Reason,&raw,&c.Created)
 c.Payload=json.RawMessage(raw)
 return c,e
}

func reviewField(reason string) string {
 switch reason {
 case "conflicting name": return "name"
 case "conflicting birth date": return "dob"
 case "conflicting sex": return "sex"
 case "conflicting colour": return "colour"
 case "conflicting sire": return "sire"
 case "conflicting dam": return "dam"
 case "conflicting registration": return "registration"
 }
 return ""
}
func fieldValue(d Dog, field string) string {
 switch field {
 case "name": return d.Name
 case "dob": return d.DOB
 case "sex": return d.Sex
 case "colour": return d.Colour
 }
 return ""
}
func recordValue(r Record, field string) string {
 switch field {
 case "name": return r.Name
 case "dob": return r.DOB
 case "sex": return r.Sex
 case "colour": return r.Colour
 case "registration": return r.Registration
 }
 return ""
}
func equivalentValue(field,a,b string) bool {
 if field=="name" || field=="colour" || field=="registration" {return normalize(a)==normalize(b)}
 return a==b
}
func equivalentReviewValue(field,registry,a,b string)bool{
 if field=="registration"{return sameRegistrationNumber(registry,a,b)}
 return equivalentValue(field,a,b)
}
func describeRef(r Ref) string {
 s:=r.Name
 if r.Registry!="" {s+=" · "+r.Registry+" "+r.Registration}
 if r.DOB!="" {s+=" · born "+r.DOB}
 if r.Sex!="" {s+=" · "+r.Sex}
 return s
}
func describeDog(d Dog) string {
 r:=Ref{Name:d.Name,DOB:d.DOB,Sex:d.Sex}
 s:=describeRef(r)
 for _,reg:=range d.Registrations {s+=" · "+reg.Registry+" "+reg.Registration}
 return s
}
func explanations(reason string) string {
 switch reason {
 case "conflicting name": return "The sources disagree about this dog's registered name. Choose which spelling to use in the index."
 case "conflicting birth date": return "The source identifies this dog but reports a different date of birth. Choose the correct date."
 case "conflicting sex": return "The source identifies this dog but reports a different sex. A change must agree with existing sire and dam relationships."
 case "conflicting colour": return "The sources report different coat colours for the same dog. Choose the value to display."
 case "conflicting registration": return "The source has a different number for a registry already recorded for this dog. A replacement is only possible if the source profile is already linked to this dog and the number is not assigned to another dog."
 case "conflicting sire": return "The source names a different father from the one already linked. Choose the correct sire; the replacement must pass identity and pedigree checks."
 case "conflicting dam": return "The source names a different mother from the one already linked. Choose the correct dam; the replacement must pass identity and pedigree checks."
 case "ambiguous or insufficient identity evidence": return "The search found candidates that could not be uniquely matched to this dog. Compare each candidate with the indexed dog. Merge its data into this dog only if it is the same dog, or keep it as a separate dog. Compatible existing duplicates can be consolidated after confirmation; conflicting identities and unsafe pedigree relationships block the merge."
 case "conflicting dog identity","conflicting offspring identity": return "The reported registration, source profile, date or sex disagrees with existing identity evidence. This may be a different dog; accepting it automatically could merge unrelated pedigrees."
 case "ambiguous sire","ambiguous dam": return "The proposed parent matches inconsistent identity evidence or multiple existing dogs. Confirm the parent's registration before changing the relationship."
 case "parent sex conflict": return "The proposed parent has a sex inconsistent with the sire or dam role. The relationship was not added."
 case "parent birth date not earlier than child": return "The proposed parent was born on or after the child. The relationship was not added."
 case "pedigree cycle": return "The proposed relationship would make a dog its own ancestor. The relationship was not added."
 case "invalid parent relationship": return "The proposed parent is the child itself or already occupies the other parent role. The relationship was not added."
 case "unverified offspring relationship": return "The source lists an offspring, but neither parent could be verified against this dog. No offspring relationship was added."
 }
 return "The source could not be safely reconciled with the indexed data. Review the evidence before making changes."
}

// An existing profile mapping or an exact registration is strong evidence, but
// if either points at another dog, no field decision may override that fact.
func reviewAnchor(ctx context.Context,q querier,dog int64, source string,r Ref) (bool,error) {
 if source=="" || r.ID=="" {return false,nil}
 var ids []int64
 var e error
 if stable:=stableProfilePrefix(source,r.ID);stable!=""{
  ids,e=idsFor(ctx,q,`SELECT dog_id FROM observations WHERE source=$1 AND split_part(source_id,'/',1)=$2 UNION SELECT dog_id FROM registrations WHERE registry=$3 AND number=$4 AND $3<>'' AND $4<>''`,source,stable,normalize(r.Registry),normalize(r.Registration))
 }else{
  ids,e=idsFor(ctx,q,`SELECT dog_id FROM observations WHERE source=$1 AND source_id=$2 UNION SELECT dog_id FROM registrations WHERE registry=$3 AND number=$4 AND $3<>'' AND $4<>''`,source,r.ID,normalize(r.Registry),normalize(r.Registration))
 }
 return len(ids)==1 && ids[0]==dog,e
}
func evidenceFor(ctx context.Context,q querier,source,sid string,r Record) (reviewEvidence,error) {
 v:=reviewEvidence{Source:source,SourceID:sid,URL:safeSourceURL(r.URL)}
 var catalogueURL string
 e:=q.QueryRowContext(ctx,"SELECT filenames,COALESCE(payload->>'url','') FROM catalogue WHERE source=$1 AND source_id=$2",source,sid).Scan(pq.Array(&v.Files),&catalogueURL)
 if v.URL==""{v.URL=safeSourceURL(catalogueURL)}
 if e!=nil && !errors.Is(e,sql.ErrNoRows) {return v,e}
 rows,e:=q.QueryContext(ctx,`SELECT kind,location FROM source_locations WHERE source=$1 AND source_id=$2 ORDER BY kind,location`,source,sid)
 if e!=nil{return v,e}
 defer rows.Close()
 for rows.Next(){
  var kind,loc string
  if e=rows.Scan(&kind,&loc);e!=nil{return v,e}
  if kind=="file" {
   found:=false;for _,f:=range v.Files {if f==loc {found=true}}
   if !found {v.Files=append(v.Files,loc)}
  }else if v.URL=="" {v.URL=safeSourceURL(loc)}
 }
 return v,rows.Err()
}
func rejectedParentReport(ctx context.Context,q querier,child,current int64,role,source string,r Ref)(bool,error){
 ids,e:=idsFor(ctx,q,`SELECT dog_id FROM observations WHERE source=$1 AND source_id=$2 AND $2<>'' UNION SELECT dog_id FROM registrations WHERE registry=$3 AND number=$4 AND $3<>'' AND $4<>''`,source,r.ID,normalize(r.Registry),normalize(r.Registration))
 if e!=nil||len(ids)!=1{return false,e}
 return rejectedParentID(ctx,q,child,current,ids[0],role)
}
func rejectedParentID(ctx context.Context,q querier,child,current,reported int64,role string)(bool,error){
 var found bool
 e:=q.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM conflict_value_decisions WHERE dog_id=$1 AND field=$2 AND accepted=$3 AND rejected=$4)",child,role,fmt.Sprint(current),fmt.Sprint(reported)).Scan(&found)
 return found,e
}
func parentID(d Dog,field string)*int64 {if field=="sire"{return d.SireID};return d.DamID}
func parentRef(r Record,field string)*Ref {if field=="sire"{return r.Sire};return r.Dam}

// Use the current DB state, including legacy conflict payloads, to render the
// comparison. The token prevents saving a decision against a changed review.
func prepareReview(ctx context.Context,q querier,c *reviewItem) error {
 c.Field=reviewField(c.Reason)
 c.Explanation=explanations(c.Reason)
 if c.DogID==0{
  if c.Reason==identityReviewReason{c.Explanation+=" Merge unavailable: there is no indexed dog associated with this conflict."}
  return nil
 }
 d,e:=dogByID(ctx,q,c.DogID);if e!=nil{return e}
 c.DogName=d.Name
 _=json.Unmarshal(c.Payload,&c.record)
 c.ref=c.record.Ref
 if c.Reason=="conflicting dog identity" && validRef(c.ref)==nil {
  anchored,err:=reviewAnchor(ctx,q,d.ID,c.Source,c.ref);if err!=nil{return err}
  if anchored{
   var fields []string
   for _,f:=range []string{"dob","sex"}{old,next:=fieldValue(d,f),recordValue(c.record,f);if old!=""&&next!=""&&old!=next{fields=append(fields,f)}}
   for _,reg:=range d.Registrations{if reg.Registry==normalize(c.ref.Registry)&&reg.NumberDifferent(c.ref){fields=append(fields,"registration");break}}
   if len(fields)==1{c.Field=fields[0];reason:="conflicting "+c.Field;if c.Field=="dob"{reason="conflicting birth date"};c.Explanation=explanations(reason)}
  }
 }
 var mergePlan dogMergePlan
 if c.Reason==dogIdentityReason{
  mergePlan,e=directDogMergePlan(ctx,q,d,c.Source,c.SourceID,c.record);if e!=nil{return e}
  c.CanMergeDog,c.MergeFrom,c.MergeBlocked,c.MergeWarning=mergePlan.Allowed,mergePlan.Donor.ID,mergePlan.Blocked,mergePlan.Warning
  if c.CanMergeDog{c.Explanation="The source profile is compatible with the indexed identity. If you have verified that these are the same dog, merge the source data. Existing nonempty values and parent links are retained; disagreements remain subject to review."}
 }
 c.Current=describeDog(d)
 c.Incoming=describeRef(c.ref)
 incoming,e:=evidenceFor(ctx,q,c.Source,c.SourceID,c.record);if e!=nil{return e}
 c.IncomingSources=[]reviewEvidence{incoming}
 var parent Dog
 if c.Field=="sire"||c.Field=="dam"{
  if p:=parentRef(c.record,c.Field);p!=nil{c.ref=*p}
  if id:=parentID(d,c.Field);id!=nil{
   parent,e=dogByID(ctx,q,*id);if e!=nil{return e}
   c.Current=describeDog(parent);c.currentKey=fmt.Sprint(parent.ID)
  }
  c.Incoming=describeRef(c.ref);c.incomingKey=string(jsonBytes(c.ref))
  c.CanAccept=parent.ID!=0 && validRef(c.ref)==nil && (c.ref.Sex==""||c.Field=="sire"&&c.ref.Sex=="M"||c.Field=="dam"&&c.ref.Sex=="F")
  if parent.ID!=0{
   c.parentReportLocations,e=reviewParentReportLocations(ctx,q,*c);if e!=nil{return e}
   c.CanKeepSource=len(c.parentReportLocations)>0
   // Legacy conflicts may contain only a parent Ref, and its reporting
   // profile URL may survive solely in an observation or catalogue row.
   for _,loc:=range c.parentReportLocations{
    if loc.Kind=="file"{
     found:=false;for _,filename:=range c.IncomingSources[0].Files{if filename==loc.Location{found=true;break}}
     if !found{c.IncomingSources[0].Files=append(c.IncomingSources[0].Files,loc.Location)}
    }else if c.IncomingSources[0].URL==""{c.IncomingSources[0].URL=loc.Location}
   }
  }
 }else if c.Field!="" {
  var currentRegistrations []string
  if c.Field=="registration"{
   c.Current=""
   for _,reg:=range d.Registrations{if reg.Registry==normalize(c.ref.Registry){currentRegistrations=append(currentRegistrations,reg.Registration)}}
   if len(currentRegistrations)>0{c.Current=currentRegistrations[0]}
  }else{c.Current=fieldValue(d,c.Field)}
  c.Incoming=recordValue(c.record,c.Field)
  c.currentKey,c.incomingKey=c.Current,c.Incoming
  c.CanAccept,e=reviewAnchor(ctx,q,d.ID,c.Source,c.ref);if e!=nil{return e}
  c.CanAccept=c.CanAccept && c.ref.ID==c.SourceID && c.Incoming!="" && c.Current!="" && !equivalentReviewValue(c.Field,c.ref.Registry,c.Current,c.Incoming) && validRef(c.ref)==nil
  if c.Field=="registration"{
   var linked bool
   e=q.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM observations WHERE source=$1 AND source_id=$2 AND dog_id=$3)",c.Source,c.SourceID,d.ID).Scan(&linked)
   if e!=nil{return e};c.CanAccept=c.CanAccept&&linked
   c.Current=c.ref.Registry+" "+strings.Join(currentRegistrations,", ");c.Incoming=c.ref.Registry+" "+c.Incoming
  }
 }
 if c.Field!=""{
  rows,e:=q.QueryContext(ctx,"SELECT source,source_id,payload FROM observations WHERE dog_id=$1 ORDER BY source,source_id",d.ID);if e!=nil{return e}
  type obs struct{source,id string;r Record};var found []obs
  for rows.Next(){var o obs;var raw []byte;if e=rows.Scan(&o.source,&o.id,&raw);e!=nil{rows.Close();return e};if json.Unmarshal(raw,&o.r)==nil{found=append(found,o)}}
  e=rows.Err();rows.Close();if e!=nil{return e}
  for _,o:=range found{
   value:=recordValue(o.r,c.Field)
   agrees:=value!=""&&equivalentReviewValue(c.Field,c.ref.Registry,value,c.currentKey)
   if c.Field=="registration"{agrees=agrees&&normalize(o.r.Registry)==normalize(c.ref.Registry)}
   if parent.ID!=0{p:=parentRef(o.r,c.Field);agrees=p!=nil&&(identityMatch(parent,*p)||normalize(parent.Name)==normalize(p.Name)&&compatible(parent,*p))
    if agrees{for _,reg:=range parent.Registrations{if reg.Registry==normalize(p.Registry)&&reg.NumberDifferent(*p){agrees=false}}}}
   if agrees {v,e:=evidenceFor(ctx,q,o.source,o.id,o.r);if e!=nil{return e};c.CurrentSources=append(c.CurrentSources,v)}
  }
  if len(c.CurrentSources)==0 {c.CurrentSources=[]reviewEvidence{{Source:"Indexed value (original source not recorded)"}}}
 }else if c.Reason==identityReviewReason{
  var records []Sourced
  if json.Unmarshal(c.Payload,&records)!=nil||len(records)==0{
   c.Explanation+=" Merge unavailable: this conflict has no usable stored candidate records. Refresh the lookup or provide verified source data."
  }else{
   for i,s:=range records{
    v,e:=identityCandidate(ctx,q,d,s,i+1);if e!=nil{return e}
    c.Candidates=append(c.Candidates,v)
   }
  }
  c.Incoming=""
 }
 // Include canonical values as well as actual stored source reports.
 // Raw observations can disagree with the canonical value; label them as
 // evidence, not as the accepted value.
 currentRaw,e:=indexedReviewRaw(ctx,q,d,parent);if e!=nil{return e}
 c.CurrentRaw=currentRaw
 if c.Field!=""{
  c.ValueOptions,e=reviewValueOptions(ctx,q,*c,d,parent);if e!=nil{return e}
 }
 if c.Reason==identityReviewReason{
  c.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{c.ID,d,c.Payload,c.Candidates})))
 }else if c.Reason==dogIdentityReason{
  c.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{c.ID,d,c.Payload,mergePlan,c.currentKey,c.incomingKey})))
 }else{c.Token=fmt.Sprintf("%x",sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s:%s",c.ID,c.currentKey,c.incomingKey,c.Payload))))}
 if c.Field!=""{c.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{c.Token,c.ValueOptions,c.CurrentRaw})))}
 return nil
}

// A parent conflict can carry only a Ref rather than the reporting dog
// record. Recover locations using the reporting source ID, never the ID
// of the disputed parent. Preserve actual links, files and lookup links.
func reviewParentReportLocations(ctx context.Context,q querier,c reviewItem)([]SourceLocation,error){
 if c.Source==""||c.SourceID==""||c.Field!="sire"&&c.Field!="dam"{return nil,nil}
 locations:=[]SourceLocation{}
 seen:=map[string]bool{}
 add:=func(kind,location string){
  switch kind{
  case "file":
   name,e:=sourceFilename(location);if e!=nil{return};location=name
  case "url","lookup":location=safeSourceURL(location)
  default:return
  }
  if location==""||seen[kind+"\x00"+location]{return}
  seen[kind+"\x00"+location]=true
  locations=append(locations,SourceLocation{Source:c.Source,SourceID:c.SourceID,Kind:kind,Relation:"disputed_"+c.Field,Location:location})
 }
 add("url",c.record.URL)
 rows,e:=q.QueryContext(ctx,`SELECT kind,location FROM source_locations WHERE source=$1 AND source_id=$2
  UNION SELECT 'url',COALESCE(payload->>'url','') FROM catalogue WHERE source=$1 AND source_id=$2
  UNION SELECT 'file',unnest(filenames) FROM catalogue WHERE source=$1 AND source_id=$2
  UNION SELECT 'url',COALESCE(payload->>'url','') FROM observations WHERE source=$1 AND source_id=$2
  ORDER BY 1,2`,c.Source,c.SourceID)
 if e!=nil{return nil,e}
 defer rows.Close()
 for rows.Next(){var kind,location string
  if e=rows.Scan(&kind,&location);e!=nil{return nil,e}
  add(kind,location)
 }
 return locations,rows.Err()
}

func keepParentWithSource(ctx context.Context,tx *sql.Tx,c reviewItem)error{
 if !c.CanKeepSource||c.DogID==0||c.currentKey==""||c.Field!="sire"&&c.Field!="dam"||len(c.parentReportLocations)==0{return errReviewInvalid}
 for _,loc:=range c.parentReportLocations{
  // Attach disputed evidence to the dog under review. Do not write an
  // observation/identity anchor, attach it to the accepted parent, or
  // change any pedigree fields.
  if _,e:=tx.ExecContext(ctx,`INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location)
   VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,c.DogID,loc.Source,loc.SourceID,loc.Kind,loc.Relation,loc.Location);e!=nil{return e}
 }
 return nil
}

func indexedReviewRaw(ctx context.Context,q querier,d,parent Dog)(json.RawMessage,error){
 type rawObservation struct{
  Source string `json:"source"`
  SourceID string `json:"source_id"`
  Payload json.RawMessage `json:"payload"`
 }
 observations:=[]rawObservation{}
 rows,e:=q.QueryContext(ctx,"SELECT source,source_id,payload FROM observations WHERE dog_id=$1 ORDER BY source,source_id",d.ID);if e!=nil{return nil,e}
 defer rows.Close()
 for rows.Next(){var o rawObservation;var raw []byte
  if e=rows.Scan(&o.Source,&o.SourceID,&raw);e!=nil{return nil,e}
  o.Payload=json.RawMessage(raw);observations=append(observations,o)
 }
 if e=rows.Err();e!=nil{return nil,e}
 current:=map[string]any{"dog":d,"observations":observations}
 if parent.ID!=0{current["currently_linked_parent"]=parent}
 return json.RawMessage(jsonBytes(current)),nil
}

// Store value discrepancies without changing identity checks or observations.
func recordValueConflicts(ctx context.Context,tx *sql.Tx,d Dog,s string,r Record, fields ...string) error{
 for _,field:=range fields{
  old,next:=fieldValue(d,field),recordValue(r,field)
  reason:="conflicting "+field;if field=="dob"{reason="conflicting birth date"}
  if field=="registration"{for _,reg:=range d.Registrations{if reg.Registry==normalize(r.Registry){old=reg.Registration;break}}}
  if old==""||next==""||equivalentReviewValue(field,r.Registry,old,next){continue}
  var reviewed bool
  if e:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM conflict_value_decisions WHERE dog_id=$1 AND field=$2 AND (accepted=$3 AND rejected=$4 OR accepted=$5 AND rejected=$6))",d.ID,decisionField(field,r.Ref),decisionValue(field,old,r.Ref),decisionValue(field,next,r.Ref),legacyDecisionValue(field,old),legacyDecisionValue(field,next)).Scan(&reviewed);e!=nil{return e}
  if reviewed{continue}
  if e:=conflict(ctx,tx,d.ID,s,r.ID,reason,r);e!=nil{return e}
 }
 return nil
}

func decisionField(field string,r Ref)string{
 if field=="registration"{return field+":"+normalize(r.Registry)}
 return field
}
func decisionValue(field,value string,r Ref)string{
 if field=="registration"&&normalize(r.Registry)=="lof"{
  if base:=lofBase(value);base!=""{return "lof-base:"+base}
 }
 return legacyDecisionValue(field,value)
}
func legacyDecisionValue(field,value string)string{
 if field=="name"||field=="colour"||field=="registration"{return normalize(value)}
 return value
}
var errReviewInvalid=errors.New("the selected value cannot be applied safely; check the dog's identity and pedigree")

func applyReview(ctx context.Context,tx *sql.Tx,c reviewItem) error{
 if !c.CanAccept{return errReviewInvalid}
 d,e:=dogByID(ctx,tx,c.DogID);if e!=nil{return e}
 switch c.Field {
 case "name":
  _,e=tx.ExecContext(ctx,"UPDATE dogs SET name=$2,norm=$3 WHERE id=$1",d.ID,c.Incoming,normalize(c.Incoming))
 case "colour":
  _,e=tx.ExecContext(ctx,"UPDATE dogs SET colour=$2 WHERE id=$1",d.ID,c.Incoming)
 case "dob":
  var invalid bool
  e=tx.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM dogs WHERE (id IN ($2,$3) AND dob>=$4::date) OR ((sire_id=$1 OR dam_id=$1) AND dob<=$4::date))`,d.ID,d.SireID,d.DamID,c.Incoming).Scan(&invalid)
  if e!=nil{return e};if invalid{return errReviewInvalid}
  _,e=tx.ExecContext(ctx,"UPDATE dogs SET dob=$2::date WHERE id=$1",d.ID,c.Incoming)
 case "sex":
  var invalid bool
  e=tx.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM dogs WHERE ($2='F' AND sire_id=$1) OR ($2='M' AND dam_id=$1))`,d.ID,c.Incoming).Scan(&invalid)
  if e!=nil{return e};if invalid{return errReviewInvalid}
  _,e=tx.ExecContext(ctx,"UPDATE dogs SET sex=$2 WHERE id=$1",d.ID,c.Incoming)
 case "registration":
  registry,number:=normalize(c.ref.Registry),normalize(c.ref.Registration)
  if registry==""||number==""{return errReviewInvalid}
  var occupied bool
  e=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM registrations WHERE registry=$1 AND number=$2 AND dog_id<>$3)",registry,number,d.ID).Scan(&occupied)
  if e!=nil{return e};if occupied{return errReviewInvalid}
  // A verified change to a different registration may replace several
  // compatible LOF aliases. Updating all rows to one number would violate
  // the primary key. Preserve the old reports in source observations.
  if _,e=tx.ExecContext(ctx,"DELETE FROM registrations WHERE dog_id=$1 AND registry=$2",d.ID,registry);e!=nil{return e}
  _,e=tx.ExecContext(ctx,"INSERT INTO registrations(dog_id,registry,number) VALUES($1,$2,$3)",d.ID,registry,number)
 case "sire","dam":
  ref:=c.ref
  if ref.Sex==""{if c.Field=="sire"{ref.Sex="M"}else{ref.Sex="F"}}
  // Keep the entire old pedigree if resolving or validating the replacement fails.
  id,err:=resolve(ctx,tx,c.Source,ref,0);if err!=nil{return err}
  if c.Field=="sire"{_,e=tx.ExecContext(ctx,"UPDATE dogs SET sire_id=NULL WHERE id=$1",d.ID)}else{_,e=tx.ExecContext(ctx,"UPDATE dogs SET dam_id=NULL WHERE id=$1",d.ID)}
  if e!=nil{return e}
  if e=setParent(ctx,tx,d.ID,id,c.Field,c.Source,c.SourceID,ref);e!=nil{return e}
  s:=Sourced{Source:c.Source,Record:Record{Ref:Ref{ID:c.SourceID}}}
  if len(c.IncomingSources)>0{s.Record.URL=c.IncomingSources[0].URL;s.Filenames=c.IncomingSources[0].Files}
  if e=saveSourceLocations(ctx,tx,id,s,c.Field);e!=nil{return e}
  if old:=parentID(d,c.Field);old!=nil&&*old!=id{
   _,e=tx.ExecContext(ctx,"INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",d.ID,c.Field,fmt.Sprint(id),fmt.Sprint(*old))
   if e!=nil{return e}
  }
 default:return errReviewInvalid
 }
 if e!=nil{return e}
 if c.Field!="sire"&&c.Field!="dam"{
  // Preserve the actual report, including unselected fields. Do not copy
  // those other fields to the canonical dog.
  onConflict:="DO UPDATE SET payload=EXCLUDED.payload,observed_at=now() WHERE observations.dog_id=EXCLUDED.dog_id"
  if c.preserveObservation{onConflict="DO NOTHING"}
  _,e=tx.ExecContext(ctx,`INSERT INTO observations(source,source_id,dog_id,payload) VALUES($1,$2,$3,$4) ON CONFLICT(source,source_id) `+onConflict,c.Source,c.SourceID,d.ID,string(c.Payload))
  if e!=nil{return e}
  s:=Sourced{Source:c.Source,Record:c.record}
  if len(c.IncomingSources)>0{s.Record.URL=c.IncomingSources[0].URL;s.Filenames=c.IncomingSources[0].Files}
  if e=saveSourceLocations(ctx,tx,d.ID,s,"record");e!=nil{return e}
 }
 return invalidateAncestorSearch(ctx,tx,d.ID)
}

func (a App) resolveReview(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 var in struct{Choice string `json:"choice"`;Token string `json:"token"`;Candidate int `json:"candidate,omitempty"`;Option *int `json:"option,omitempty"`}
 if !decode(w,r,&in){return}
 if in.Choice!="current"&&in.Choice!="current_with_source"&&in.Choice!="incoming"&&in.Choice!="merge"&&in.Choice!="separate"&&in.Choice!="merge_dog"&&in.Choice!="value_choice"{problem(w,400,"Choose a value or identity decision");return}
 ctx:=r.Context();tx,e:=a.DB.BeginTx(ctx,nil);if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 if e=lock(ctx,tx);e!=nil{a.fail(w,e);return}
 c,e:=scanReview(tx.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE id=$1 AND NOT resolved FOR UPDATE",id))
 if e!=nil{a.fail(w,e);return}
 if e=prepareReview(ctx,tx,&c);e!=nil{a.fail(w,e);return}
 if c.Token!=in.Token{problem(w,409,"This conflict changed. Refresh the review before choosing.");return}
 if in.Choice=="merge_dog"{
  target,err:=mergeDirectDogReview(ctx,tx,c)
  if err!=nil{
   if errors.Is(err,errReviewInvalid)||errors.Is(err,errConflict){problem(w,409,"The dogs cannot be merged safely. No changes were saved. Refresh the review and check the identity and pedigree.");return}
   a.fail(w,err);return
  }
  if _,e=tx.ExecContext(ctx,"UPDATE conflicts SET resolved=true,resolution='merge_dog',resolved_at=now() WHERE id=$1",id);e!=nil{a.fail(w,e);return}
  if e=tx.Commit();e!=nil{a.fail(w,e);return}
  logger(ctx).Info("dog identity merged","conflict_id",id,"dog_id",target,"absorbed_dog_id",c.MergeFrom)
  writeJSON(w,200,map[string]any{"ok":true,"dog_id":target});return
 }
 if in.Choice=="merge"||in.Choice=="separate"{
  target,complete,err:=applyIdentityReview(ctx,tx,c,in.Candidate,in.Choice)
  if err!=nil{
   if errors.Is(err,errReviewInvalid)||errors.Is(err,errConflict){problem(w,409,"The candidate conflicts with an existing identity or pedigree. No changes were saved.");return}
   a.fail(w,err);return
  }
  if complete{if _,e=tx.ExecContext(ctx,"UPDATE conflicts SET resolved=true,resolution='identity reviewed',resolved_at=now() WHERE id=$1",id);e!=nil{a.fail(w,e);return}}
  if e=tx.Commit();e!=nil{a.fail(w,e);return}
  logger(ctx).Info("identity candidate reviewed","conflict_id",id,"choice",in.Choice,"candidate",in.Candidate,"target_dog_id",target,"complete",complete)
  writeJSON(w,200,map[string]any{"ok":true,"dog_id":target,"complete":complete})
  return
 }

 if in.Choice=="value_choice"{
  if in.Option==nil||c.Field==""{problem(w,400,"Choose an available field value");return}
  if e=applyValueChoice(ctx,tx,c,*in.Option);e!=nil{
   if errors.Is(e,errReviewInvalid)||errors.Is(e,errConflict){problem(w,409,"The selected value conflicts with an existing identity or pedigree relationship. No changes were saved.");return}
   a.fail(w,e);return
  }
 }
 if in.Choice=="current_with_source"{
  if e=keepParentWithSource(ctx,tx,c);e!=nil{
   if errors.Is(e,errReviewInvalid){problem(w,409,"No source link or filename is available for this parent conflict. No changes were saved.");return}
   a.fail(w,e);return
  }
 }
 if in.Choice=="incoming"{
  if e=applyReview(ctx,tx,c);e!=nil{
   if errors.Is(e,errReviewInvalid)||errors.Is(e,errConflict){problem(w,409,"The selected value conflicts with an existing identity or pedigree relationship. No changes were saved.");return}
   a.fail(w,e);return
  }
 }
 if in.Choice!="value_choice"&&c.Field!=""&&c.Field!="sire"&&c.Field!="dam"{
  accepted,rejected:=c.currentKey,c.incomingKey
  if in.Choice=="incoming"{accepted,rejected=rejected,accepted}
  if accepted!=""&&rejected!=""{
   if _,e=tx.ExecContext(ctx,"INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",c.DogID,decisionField(c.Field,c.ref),decisionValue(c.Field,accepted,c.ref),decisionValue(c.Field,rejected,c.ref));e!=nil{a.fail(w,e);return}
  }
 }
 if _,e=tx.ExecContext(ctx,"UPDATE conflicts SET resolved=true,resolution=$2,resolved_at=now() WHERE id=$1",id,in.Choice);e!=nil{a.fail(w,e);return}
 if e=tx.Commit();e!=nil{a.fail(w,e);return}
 logger(ctx).Info("conflict reviewed","conflict_id",id,"choice",in.Choice)
 writeJSON(w,200,map[string]bool{"ok":true})
}
