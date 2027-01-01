package main

import (
 "context"
 "database/sql"
 "encoding/json"
 "fmt"
 "strings"
)

// Each option retains the exact report that supplied its value. Never infer
// a missing field from another source or interpret a bare parent Ref as a dog.
type reviewValueOption struct {
 ID int `json:"id"`
 Value string `json:"value"`
 Evidence reviewEvidence `json:"evidence"`
 Raw json.RawMessage `json:"raw"`
 Current bool `json:"current"`
 CanAccept bool `json:"can_accept"`
 Blocked string `json:"blocked,omitempty"`
 record Record
 ref Ref
 key string
 verified bool
 conflictIDs []int64
}

func reviewValueOptions(ctx context.Context,q querier,c reviewItem,d,parent Dog)([]reviewValueOption,error){
 type report struct {source,sid,reason string; raw json.RawMessage; conflictID int64}
 reports:=[]report{{c.Source,c.SourceID,c.Reason,c.Payload,c.ID}}
 // Include historical conflict payloads, even when resolved, and the latest
 // catalogue payload of a profile already mapped to this dog.
 rows,e:=q.QueryContext(ctx,`
 SELECT source,source_id,'' AS reason,payload,0::bigint AS conflict_id FROM observations WHERE dog_id=$1
 UNION ALL
 SELECT c.source,c.source_id,'',c.payload,0::bigint FROM catalogue c
 JOIN observations o USING(source,source_id) WHERE o.dog_id=$1
 UNION ALL
 SELECT source,source_id,reason,payload,id FROM conflicts WHERE dog_id=$1
 ORDER BY 1,2,3,5,4`,d.ID)
 if e!=nil{return nil,e}
 for rows.Next(){
  var r report;var raw []byte
  if e=rows.Scan(&r.source,&r.sid,&r.reason,&raw,&r.conflictID);e!=nil{rows.Close();return nil,e}
  r.raw=raw;reports=append(reports,r)
 }
 e=rows.Err();rows.Close();if e!=nil{return nil,e}
 options:=[]reviewValueOption{}
 seen:=map[string]int{}
 isParent:=c.Field=="sire"||c.Field=="dam"
 for _,r:=range reports{
  var rec Record
  if json.Unmarshal(r.raw,&rec)!=nil{continue}
  // A conflict explicitly about a parent can contain only the parent Ref.
  // Other parent-related payloads are not full child records.
  role:=reviewField(r.reason)
  parentReport:=role=="sire"||role=="dam"||r.reason=="ambiguous sire"||r.reason=="ambiguous dam"||r.reason=="parent sex conflict"||r.reason=="parent birth date not earlier than child"||r.reason=="pedigree cycle"||r.reason=="invalid parent relationship"
  // Other conflict shapes (such as offspring records and arrays of search
  // candidates) must not be interpreted as evidence about this dog's fields.
  full:=!parentReport&&r.sid!=""&&rec.ID==r.sid&&r.reason!="conflicting offspring identity"&&r.reason!="unverified offspring relationship"
  directParent:=isParent&&role==c.Field
  if !full&&!directParent{continue}
  ref:=rec.Ref
  value:=recordValue(rec,c.Field)
  if isParent{
   if p:=parentRef(rec,c.Field);p!=nil{ref=*p}else if !directParent{continue}
   if strings.TrimSpace(ref.Name)==""{continue}
   value=describeRef(ref)
  }else if c.Field=="registration"{
   if normalize(ref.Registry)!=normalize(c.ref.Registry){continue}
  }
  if strings.TrimSpace(value)==""{continue}
  // Deduplicate identical reports found in the conflict, catalogue and
  // observations while retaining the source and all relevant conflict IDs.
  key:=r.source+"\x00"+r.sid+"\x00"+string(jsonBytes(rec))
  if idx,ok:=seen[key];ok{
   if role==c.Field&&r.conflictID!=0{options[idx].conflictIDs=append(options[idx].conflictIDs,r.conflictID)}
   continue
  }
  o:=reviewValueOption{ID:len(options)+1,Value:value,Raw:r.raw,record:rec,ref:ref,key:value}
  if role==c.Field&&r.conflictID!=0{o.conflictIDs=append(o.conflictIDs,r.conflictID)}
  o.Evidence,e=evidenceFor(ctx,q,r.source,r.sid,rec);if e!=nil{return nil,e}
  if validRef(ref)==nil{
   if directParent{
    // Same-field parent conflicts were generated against this child.
    o.verified=true
   }else{
    o.verified,e=reviewAnchor(ctx,q,d.ID,r.source,rec.Ref);if e!=nil{return nil,e}
   }
   if isParent{
    o.key=""
    owners,err:=identityOwners(ctx,q,r.source,ref);if err!=nil{return nil,err}
    if len(owners)>1{o.verified=false}
    for owner:=range owners{if len(owners)==1{o.key=fmt.Sprint(owner)}}
    o.Current=parent.ID!=0&&o.key==fmt.Sprint(parent.ID)
    if len(owners)==0&&parent.ID!=0&&normalize(ref.Name)==normalize(parent.Name)&&compatible(parent,ref){
     agrees:=true
     for _,reg:=range parent.Registrations{if reg.Registry==normalize(ref.Registry)&&reg.NumberDifferent(ref){agrees=false}}
     if agrees{o.Current=true;o.key=fmt.Sprint(parent.ID)}
    }
    otherRole:="sire";if c.Field=="sire"{otherRole="dam"}
    other:=parentID(d,otherRole)
    if ref.Sex!=""&&((c.Field=="sire"&&ref.Sex!="M")||(c.Field=="dam"&&ref.Sex!="F"))||
     owners[d.ID]||other!=nil&&owners[*other]||ref.DOB!=""&&d.DOB!=""&&ref.DOB>=d.DOB{o.verified=false}
   }else{
    o.Current=equivalentReviewValue(c.Field,c.ref.Registry,c.currentKey,value)
    if c.Field=="registration"{
     var linked bool
     e=q.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM observations WHERE source=$1 AND source_id=$2 AND dog_id=$3)",r.source,r.sid,d.ID).Scan(&linked)
     if e!=nil{return nil,e};o.verified=o.verified&&linked
     o.Value=ref.Registry+" "+value
    }
   }
  }
  o.CanAccept=o.verified&&!o.Current&&c.currentKey!=""
  if !o.verified{o.Blocked="This report cannot be safely matched to the indexed dog or pedigree."}
  if isParent&&directParent{
   locations,err:=reviewParentReportLocations(ctx,q,reviewItem{Source:r.source,SourceID:r.sid,Field:c.Field,record:rec});if err!=nil{return nil,err}
   for _,loc:=range locations{
    if loc.Kind=="file"{found:=false;for _,f:=range o.Evidence.Files{if f==loc.Location{found=true}};if !found{o.Evidence.Files=append(o.Evidence.Files,loc.Location)}}else if o.Evidence.URL==""{o.Evidence.URL=loc.Location}
   }
  }
  seen[key]=len(options);options=append(options,o)
 }
 return options,nil
}

// Apply a verified report under the same advisory lock and pedigree checks as
// the original two-way resolution. Also remember decisions for other verified
// reports of this field without resolving unrelated identity conflicts.
func applyValueChoice(ctx context.Context,tx *sql.Tx,c reviewItem,option int)error{
 accepted:=c.currentKey
 if accepted==""{return errReviewInvalid}
 if option!=0{
  if option<1||option>len(c.ValueOptions){return errReviewInvalid}
  o:=c.ValueOptions[option-1]
  if !o.CanAccept{return errReviewInvalid}
  selected:=c
  selected.Source,selected.SourceID=o.Evidence.Source,o.Evidence.SourceID
  selected.Payload,selected.record,selected.ref=o.Raw,o.record,o.ref
  selected.Incoming,selected.incomingKey=o.key,o.key
  selected.IncomingSources=[]reviewEvidence{o.Evidence}
  selected.CanAccept=true
  selected.preserveObservation=true
  if e:=applyReview(ctx,tx,selected);e!=nil{return e}
  accepted=o.key
 }
 parent:=c.Field=="sire"||c.Field=="dam"
 if parent{
  d,e:=dogByID(ctx,tx,c.DogID);if e!=nil{return e}
  id:=parentID(d,c.Field);if id==nil{return errReviewInvalid};accepted=fmt.Sprint(*id)
 }
 reject:=func(value string)error{
  if value==""||equivalentReviewValue(c.Field,c.ref.Registry,accepted,value){return nil}
  _,e:=tx.ExecContext(ctx,"INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",c.DogID,decisionField(c.Field,c.ref),decisionValue(c.Field,accepted,c.ref),decisionValue(c.Field,value,c.ref))
  return e
 }
 if e:=reject(c.currentKey);e!=nil{return e}
 for _,o:=range c.ValueOptions{
  if !o.verified{continue}
  if e:=reject(o.key);e!=nil{return e}
  for _,id:=range o.conflictIDs{
   if _,e:=tx.ExecContext(ctx,"UPDATE conflicts SET resolved=true,resolution='value_choice',resolved_at=now() WHERE id=$1 AND NOT resolved",id);e!=nil{return e}
  }
 }
 return nil
}
