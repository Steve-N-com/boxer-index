package main

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
)

const identityReviewReason = "ambiguous or insufficient identity evidence"

// Check a candidate against the canonical dog's identity and existing
// relationships before filling any previously missing birth date or sex.
func reviewIdentityCompatible(ctx context.Context,q querier,d Dog,r Ref)(bool,error){
 if !poCompatible(d,r){return false,nil}
 var invalid bool
 e:=q.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM dogs
 WHERE (NULLIF($2,'')::date IS NOT NULL AND ((id IN ($3,$4) AND dob>=NULLIF($2,'')::date)
 OR ((sire_id=$1 OR dam_id=$1) AND dob<=NULLIF($2,'')::date)))
 OR ($5='F' AND sire_id=$1) OR ($5='M' AND dam_id=$1))`,d.ID,r.DOB,d.SireID,d.DamID,r.Sex).Scan(&invalid)
 return !invalid,e
}

func identityCandidate(ctx context.Context,q querier,d Dog,s Sourced,index int)(reviewEvidence,error){
 v:=reviewEvidence{Source:s.Source,SourceID:s.Record.ID,URL:safeSourceURL(s.Record.URL),Files:s.Filenames,Value:describeRef(s.Record.Ref),Candidate:index}
 if s.Source==""||validateRecord(s.Record)!=nil{v.Blocked="This candidate has no valid independent source identity.";return v,nil}
 var refRaw []byte
 var saved Ref
 var decision string
 var target int64
 e:=q.QueryRowContext(ctx,"SELECT ref,decision,target_id FROM conflict_identity_decisions WHERE dog_id=$1 AND source=$2 AND source_id=$3",d.ID,s.Source,s.Record.ID).Scan(&refRaw,&decision,&target)
 if e!=nil&&!errors.Is(e,sql.ErrNoRows){return v,e}
 if e==nil&&json.Unmarshal(refRaw,&saved)==nil&&saved==s.Record.Ref{
  v.Decision,v.TargetDogID=decision,target
  return v,nil
 }
 owners,e:=identityOwners(ctx,q,s.Source,s.Record.Ref);if e!=nil{return v,e}
 if len(owners)>1{v.Blocked="The source ID or registration points to multiple existing dogs.";return v,nil}
 ok,e:=reviewIdentityCompatible(ctx,q,d,s.Record.Ref);if e!=nil{return v,e}
 v.CanMerge=ok&&(len(owners)==0||owners[d.ID])
 if len(owners)==0{v.CanSeparate=true}else if !owners[d.ID]{
  for id:=range owners{
   target,e:=dogByID(ctx,q,id);if e!=nil{return v,e}
   v.CanSeparate,e=reviewIdentityCompatible(ctx,q,target,s.Record.Ref);if e!=nil{return v,e}
   v.TargetDogID=id
  }
 }
 if !v.CanMerge&&!v.CanSeparate{v.Blocked="The candidate contradicts a registered identity or existing pedigree."}
 return v,nil
}

// Apply one candidate only. This never merges two canonical dog rows,
// changes an existing parent link automatically, or creates a duplicate
// where the source/registration already identifies an existing dog.
func applyIdentityReview(ctx context.Context,tx *sql.Tx,c reviewItem,index int,choice string)(int64,bool,error){
 if c.Reason!=identityReviewReason||c.DogID==0||index<1||index>len(c.Candidates){return 0,false,errReviewInvalid}
 v:=c.Candidates[index-1]
 if v.Candidate!=index||v.Decision!=""||choice=="merge"&&!v.CanMerge||choice=="separate"&&!v.CanSeparate{return 0,false,errReviewInvalid}
 var records []Sourced
 if json.Unmarshal(c.Payload,&records)!=nil||index>len(records){return 0,false,errReviewInvalid}
 s:=records[index-1]
 preferred:=int64(0)
 if choice=="merge"{preferred=c.DogID}
 target,e:=storeRecord(ctx,tx,s.Source,s.Record,preferred);if e!=nil{return 0,false,e}
 if choice=="merge"&&target!=c.DogID||choice=="separate"&&target==c.DogID{return 0,false,errReviewInvalid}
 if e=saveSourceLocations(ctx,tx,target,s,"record");e!=nil{return 0,false,e}
 for _,p:=range []struct{ref *Ref;role string}{{s.Record.Sire,"sire"},{s.Record.Dam,"dam"}}{
  if p.ref==nil{continue}
  parent,e:=addParent(ctx,tx,target,p.ref,p.role,s.Source,s.Record.ID);if e!=nil{return 0,false,e}
  if parent!=0{if e=saveSourceLocations(ctx,tx,parent,s,p.role);e!=nil{return 0,false,e}}
 }
 if e=invalidateAncestorSearch(ctx,tx,target);e!=nil{return 0,false,e}
 if _,e=tx.ExecContext(ctx,`INSERT INTO conflict_identity_decisions(dog_id,source,source_id,ref,decision,target_id)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(dog_id,source,source_id) DO UPDATE SET ref=EXCLUDED.ref,decision=EXCLUDED.decision,target_id=EXCLUDED.target_id,decided_at=now()`,c.DogID,s.Source,s.Record.ID,string(jsonBytes(s.Record.Ref)),choice,target);e!=nil{return 0,false,e}
 // Re-evaluate all candidates, including duplicate observations of the
 // same source ID. Leave undecided candidates visible until reviewed.
 d,e:=dogByID(ctx,tx,c.DogID);if e!=nil{return 0,false,e}
 complete:=true
 for i,item:=range records{
  state,e:=identityCandidate(ctx,tx,d,item,i+1);if e!=nil{return 0,false,e}
  if state.Decision==""{complete=false}
 }
 return target,complete,nil
}

// Do not treat a user-confirmed different dog as a candidate for this
// selected dog again. Any change to its identity fields requires fresh review.
func excludeSeparateIdentity(ctx context.Context,q querier,dog int64,records []Sourced)([]Sourced,error){
 rows,e:=q.QueryContext(ctx,"SELECT source,source_id,ref FROM conflict_identity_decisions WHERE dog_id=$1 AND decision='separate'",dog);if e!=nil{return nil,e}
 defer rows.Close()
 excluded:=map[string]Ref{}
 for rows.Next(){var source,id string;var raw []byte;var ref Ref
  if e=rows.Scan(&source,&id,&raw);e!=nil{return nil,e}
  if e=json.Unmarshal(raw,&ref);e!=nil{return nil,fmt.Errorf("read identity decision: %w",e)}
  excluded[source+"\x00"+id]=ref
 }
 if e=rows.Err();e!=nil{return nil,e}
 filtered:=make([]Sourced,0,len(records))
 for _,s:=range records{if ref,ok:=excluded[s.Source+"\x00"+s.Record.ID];ok&&ref==s.Record.Ref{continue};filtered=append(filtered,s)}
 return filtered,nil
}
