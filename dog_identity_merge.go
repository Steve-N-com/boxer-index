package main

import (
 "context"
 "database/sql"
 "fmt"
)

const dogIdentityReason="conflicting dog identity"

type dogMergePlan struct {
 Allowed bool
 Donor Dog
 Blocked string
 Warning string
}

func combineDogIdentity(d,other Dog,r Ref)Ref{
 out:=Ref{Name:d.Name,DOB:d.DOB,Sex:d.Sex}
 if out.DOB==""{out.DOB=other.DOB};if out.DOB==""{out.DOB=r.DOB}
 if out.Sex==""{out.Sex=other.Sex};if out.Sex==""{out.Sex=r.Sex}
 return out
}
func conflictingRegistrations(a,b Dog)bool{
 for _,x:=range a.Registrations{for _,y:=range b.Registrations{
  if normalize(x.Registry)==normalize(y.Registry)&&x.NumberDifferent(y){return true}
 }}
 return false
}

func directDogMergePlan(ctx context.Context,q querier,d Dog,source,sid string,r Record)(dogMergePlan,error){
 plan:=dogMergePlan{}
 block:=func(reason string)(dogMergePlan,error){plan.Blocked=reason;return plan,nil}
 warn:=func(msg string){if msg!=""{if plan.Warning!=""{plan.Warning+=" "};plan.Warning+=msg}}
 if source==""||sid!=r.ID||validateRecord(r)!=nil{return block("The report does not contain a valid source profile.")}
 owners,e:=identityOwners(ctx,q,source,r.Ref);if e!=nil{return plan,e}
 if len(owners)>1{return block("The source ID and registration identify multiple existing dogs. Resolve those identities first.")}
 if reason:=identityDifference(d,r.Ref);reason!=""{return block(reason+" Review the conflicting values first.")}
 warn(lofAliasWarning(d,r.Ref))
 if normalize(d.Name)!=normalize(r.Name)&&!owners[d.ID]{return block("The names differ and the source is not already linked to this dog.")}
 if len(owners)==0||owners[d.ID]{
  ok,e:=reviewIdentityCompatible(ctx,q,d,r.Ref);if e!=nil{return plan,e}
  if !ok{return block("The reported identity contradicts an existing pedigree relationship.")}
  plan.Allowed=true;return plan,nil
 }
 for id:=range owners{plan.Donor,e=dogByID(ctx,q,id);if e!=nil{return plan,e}}
 other:=plan.Donor
 if normalize(other.Name)!=normalize(d.Name){return block("The other indexed dog has a different name. Review the identities first.")}
 if reason:=identityDifference(d,Ref{DOB:other.DOB,Sex:other.Sex});reason!=""{return block("The other indexed dog is incompatible: "+reason)}
 if reason:=identityDifference(other,r.Ref);reason!=""{return block("The source report disagrees with the other indexed dog: "+reason)}
 if conflictingRegistrations(d,other){return block("The two indexed dogs have different registration numbers in the same registry. Review the registrations first.")}
 if plan.Warning==""{for _,reg:=range other.Registrations{warn(lofAliasWarning(d,reg));if plan.Warning!=""{break}}}
 // Preserve the selected dog's links. If a distinct donor parent is
 // explicitly represented by this report, retain that disagreement as a
 // separate parent conflict; otherwise fail rather than discard evidence.
 for _,p:=range []struct{current,donor *int64;reported *Ref}{{d.SireID,other.SireID,r.Sire},{d.DamID,other.DamID,r.Dam}}{
  if p.current!=nil&&p.donor!=nil&&*p.current!=*p.donor{
   parent,e:=dogByID(ctx,q,*p.donor);if e!=nil{return plan,e}
   if p.reported==nil||normalize(parent.Name)!=normalize(p.reported.Name)||!poCompatible(parent,*p.reported){return block("The other dog has a different linked parent not represented in this source report. Review those parent links before merging.")}
   warn("Different existing parent links will be retained on the selected dog and the source's alternative parent will be sent to Review conflicts.")
  }
 }
 sire,dam:=d.SireID,d.DamID
 if sire==nil{sire=other.SireID};if dam==nil{dam=other.DamID}
 if sire!=nil&&dam!=nil&&*sire==*dam{return block("Merging would assign the same dog to both parent roles.")}
 effective:=combineDogIdentity(d,other,r.Ref)
 for _,dog:=range []Dog{d,other}{ok,e:=reviewIdentityCompatible(ctx,q,dog,effective);if e!=nil{return plan,e};if !ok{return block("Merging would contradict an existing birth date or parent role.")}}
 reason,e:=mergeReferenceBlock(ctx,q,d,other);if e!=nil{return plan,e};if reason!=""{return block(reason)}
 plan.Allowed=true;return plan,nil
}

// Shared integrity guards for automatic and explicit human-reviewed merges.
func mergeReferenceBlock(ctx context.Context,q querier,d,other Dog)(string,error){
 blockedMerge:=func(reason string)(string,error){return reason,nil}
 var invalid bool
 e:=q.QueryRowContext(ctx,`WITH RECURSIVE a(origin,id) AS (
  SELECT id,id FROM dogs WHERE id IN ($1,$2)
  UNION SELECT a.origin,p.id FROM a JOIN dogs d ON d.id=a.id CROSS JOIN LATERAL (VALUES(d.sire_id),(d.dam_id)) p(id) WHERE p.id IS NOT NULL
 ) SELECT EXISTS(SELECT 1 FROM a WHERE origin<>id AND id IN ($1,$2))
 OR EXISTS(SELECT 1 FROM dogs WHERE sire_id IN ($1,$2) AND dam_id IN ($1,$2))`,d.ID,other.ID).Scan(&invalid)
 if e!=nil{return "",e};if invalid{return blockedMerge("Merging would create a pedigree cycle or identical parents.")}
 e=q.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM roots WHERE dog_id=$2)
 OR EXISTS(SELECT 1 FROM jobs WHERE dog_id IN ($1,$2) AND state='running')`,d.ID,other.ID).Scan(&invalid)
 if e!=nil{return "",e};if invalid{return blockedMerge("The other dog is an indexing root or a task is running. Stop the active indexing or retain the root separately before merging.")}
 // Do not silently discard conflicting decisions, root hints or conflict
 // payloads. Identical duplicate rows can be folded together.
 e=q.QueryRowContext(ctx,`SELECT
 EXISTS(SELECT 1 FROM registry_seeds a JOIN registry_seeds b ON a.source=b.source WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.source_id<>b.source_id)
 OR EXISTS(SELECT 1 FROM conflicts a JOIN conflicts b ON a.source=b.source AND a.source_id=b.source_id AND a.reason=b.reason WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.payload<>b.payload)
 OR EXISTS(SELECT 1 FROM conflict_identity_decisions a JOIN conflict_identity_decisions b ON a.source=b.source AND a.source_id=b.source_id WHERE a.dog_id=$1 AND b.dog_id=$2 AND (a.ref<>b.ref OR a.decision<>b.decision OR (a.target_id<>b.target_id AND NOT(a.target_id IN ($1,$2) AND b.target_id IN ($1,$2)))))
 OR EXISTS(SELECT 1 FROM conflict_identity_decisions WHERE decision='separate' AND dog_id IN ($1,$2) AND target_id IN ($1,$2))`,d.ID,other.ID).Scan(&invalid)
 if e!=nil{return "",e};if invalid{return blockedMerge("Existing source hints, conflict reports or identity decisions disagree. Resolve them before merging.")}
 return "",nil
}

// Consolidate only a checked duplicate with no independent indexing root.
// The selected dog's ID survives. Move all references in the same transaction.
func lockDogMergeJobs(ctx context.Context,tx *sql.Tx,d,other int64)error{
 // Worker claims don't take the advisory lock; lock these rows before
 // rechecking the plan so no absorbed job can start during the merge.
 rows,e:=tx.QueryContext(ctx,"SELECT id FROM jobs WHERE dog_id IN ($1,$2) ORDER BY id FOR UPDATE",d,other)
 if e!=nil{return e}
 for rows.Next(){var id int64;if e=rows.Scan(&id);e!=nil{rows.Close();return e}}
 e=rows.Err();rows.Close();if e!=nil{return e}
 return nil
}
func consolidateReviewDogs(ctx context.Context,tx *sql.Tx,d,other Dog,c reviewItem)error{
 if e:=lockDogMergeJobs(ctx,tx,d.ID,other.ID);e!=nil{return e}
 plan,e:=directDogMergePlan(ctx,tx,d,c.Source,c.SourceID,c.record);if e!=nil{return e}
 if !plan.Allowed||plan.Donor.ID!=other.ID{return errReviewInvalid}
 effective:=combineDogIdentity(d,other,c.record.Ref)
 merged:=d
 merged.DOB,merged.Sex=effective.DOB,effective.Sex
 if merged.Colour==""{merged.Colour=other.Colour}
 if merged.SireID==nil{merged.SireID=other.SireID}
 if merged.DamID==nil{merged.DamID=other.DamID}
 return consolidateDogs(ctx,tx,d,other,c.ID,merged)
}

// Move references and preserve original snapshots in the same transaction.
// Both callers must validate the final pedigree and lock affected jobs first.
func consolidateDogs(ctx context.Context,tx *sql.Tx,d,other Dog,conflictID int64,merged Dog)error{
 if _,e:=tx.ExecContext(ctx,"INSERT INTO dog_merge_history(absorbed_id,survivor_id,conflict_id,absorbed_snapshot,survivor_snapshot) VALUES($1,$2,$3,$4,$5)",other.ID,d.ID,conflictID,string(jsonBytes(other)),string(jsonBytes(d)));e!=nil{return e}
 if _,e:=tx.ExecContext(ctx,`UPDATE dogs SET name=$3,norm=$4,dob=NULLIF($5,'')::date,sex=$6,colour=$7,sire_id=$8,dam_id=$9 WHERE id=$1 AND id<>$2`,d.ID,other.ID,merged.Name,normalize(merged.Name),merged.DOB,merged.Sex,merged.Colour,merged.SireID,merged.DamID);e!=nil{return e}
 // Reassign duplicate source identities and children; no source is lost.
 statements:=[]string{
  "UPDATE registrations SET dog_id=$1 WHERE dog_id=$2",
  "UPDATE observations SET dog_id=$1 WHERE dog_id=$2",
  "INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location) SELECT $1,source,source_id,kind,relation,location FROM source_locations WHERE dog_id=$2 ON CONFLICT DO NOTHING",
  "DELETE FROM source_locations WHERE dog_id=$2 AND dog_id<>$1",
  "INSERT INTO registry_seeds(dog_id,source,source_id) SELECT $1,source,source_id FROM registry_seeds WHERE dog_id=$2 ON CONFLICT DO NOTHING",
  "DELETE FROM registry_seeds WHERE dog_id=$2 AND dog_id<>$1",
  "UPDATE dogs SET sire_id=CASE WHEN sire_id=$2 THEN $1 ELSE sire_id END,dam_id=CASE WHEN dam_id=$2 THEN $1 ELSE dam_id END WHERE sire_id=$2 OR dam_id=$2",
  // Preserve user pause/cancel and the shortest indexing depth.
  `UPDATE jobs a SET depth=LEAST(a.depth,b.depth),attempts=GREATEST(a.attempts,b.attempts),available_at=GREATEST(a.available_at,b.available_at),
   state=CASE WHEN 'cancelled' IN(a.state,b.state) THEN 'cancelled' WHEN 'paused' IN(a.state,b.state) THEN 'paused' WHEN 'queued' IN(a.state,b.state) THEN 'queued' WHEN 'failed' IN(a.state,b.state) THEN 'failed' ELSE 'done' END,
   lease_until=NULL,error=left(concat_ws('; ',NULLIF(a.error,''),NULLIF(b.error,'')),1000),updated_at=now()
   FROM jobs b WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.root_id=b.root_id AND a.run=b.run AND a.direction=b.direction`,
  `UPDATE manual_queries m SET job_id=a.id FROM jobs a,jobs b WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.root_id=b.root_id AND a.run=b.run AND a.direction=b.direction AND m.job_id=b.id`,
  `DELETE FROM jobs b USING jobs a WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.root_id=b.root_id AND a.run=b.run AND a.direction=b.direction`,
  "UPDATE jobs SET dog_id=$1 WHERE dog_id=$2",
  `UPDATE manual_queries a SET job_id=CASE WHEN b.run>a.run THEN b.job_id ELSE a.job_id END,run=GREATEST(a.run,b.run),
   depth=CASE WHEN a.run=b.run THEN LEAST(a.depth,b.depth) WHEN b.run>a.run THEN b.depth ELSE a.depth END,
   links=COALESCE((SELECT jsonb_agg(DISTINCT value) FROM jsonb_array_elements(a.links||b.links)),'[]'::jsonb),
   reason=left(concat_ws('; ',a.reason,b.reason),800),
   state=CASE WHEN 'pending' IN(a.state,b.state) THEN 'pending' WHEN 'dismissed' IN(a.state,b.state) THEN 'dismissed' ELSE 'done' END,updated_at=now()
   FROM manual_queries b WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.root_id=b.root_id AND a.direction=b.direction AND a.source=b.source`,
  `DELETE FROM manual_queries b USING manual_queries a WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.root_id=b.root_id AND a.direction=b.direction AND a.source=b.source`,
  "UPDATE manual_queries SET dog_id=$1 WHERE dog_id=$2",
  `UPDATE conflicts a SET resolved=a.resolved AND b.resolved,resolution=CASE WHEN a.resolved AND b.resolved THEN a.resolution ELSE '' END,resolved_at=CASE WHEN a.resolved AND b.resolved THEN a.resolved_at ELSE NULL END FROM conflicts b WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.source=b.source AND a.source_id=b.source_id AND a.reason=b.reason`,
  `DELETE FROM conflicts b USING conflicts a WHERE a.dog_id=$1 AND b.dog_id=$2 AND a.source=b.source AND a.source_id=b.source_id AND a.reason=b.reason`,
  "UPDATE conflicts SET dog_id=$1 WHERE dog_id=$2",
  `INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) SELECT $1,field,accepted,rejected FROM conflict_value_decisions WHERE dog_id=$2 ON CONFLICT DO NOTHING`,
  "DELETE FROM conflict_value_decisions WHERE dog_id=$2 AND dog_id<>$1",
  `INSERT INTO conflict_value_decisions(dog_id,field,accepted,rejected) SELECT dog_id,field,CASE WHEN accepted=$2::text THEN $1::text ELSE accepted END,CASE WHEN rejected=$2::text THEN $1::text ELSE rejected END FROM conflict_value_decisions WHERE field IN ('sire','dam') AND ($2::text IN(accepted,rejected)) ON CONFLICT DO NOTHING`,
  `DELETE FROM conflict_value_decisions WHERE field IN ('sire','dam') AND ($2::text IN(accepted,rejected)) AND $1<>$2`,
  `INSERT INTO conflict_identity_decisions(dog_id,source,source_id,ref,decision,target_id,decided_at) SELECT $1,source,source_id,ref,decision,CASE WHEN target_id=$2 THEN $1 ELSE target_id END,decided_at FROM conflict_identity_decisions WHERE dog_id=$2 ON CONFLICT DO NOTHING`,
  "DELETE FROM conflict_identity_decisions WHERE dog_id=$2 AND dog_id<>$1",
  "UPDATE conflict_identity_decisions SET target_id=$1 WHERE target_id=$2",
  "DELETE FROM ancestor_index_cache WHERE dog_id IN ($1,$2)",
  "DELETE FROM dogs WHERE id=$2 AND id<>$1",
 }
 for i,stmt:=range statements{if _,e:=tx.ExecContext(ctx,stmt,d.ID,other.ID);e!=nil{return fmt.Errorf("consolidate dog references step %d: %w",i,e)}}
 if _,e:=tx.ExecContext(ctx,"UPDATE ancestor_cache_revision SET revision=revision+1 WHERE id=1");e!=nil{return e}
 return nil
}

func mergeDirectDogReview(ctx context.Context,tx *sql.Tx,c reviewItem)(int64,error){
 if c.Reason!=dogIdentityReason||!c.CanMergeDog{return 0,errReviewInvalid}
 d,e:=dogByID(ctx,tx,c.DogID);if e!=nil{return 0,e}
 plan,e:=directDogMergePlan(ctx,tx,d,c.Source,c.SourceID,c.record);if e!=nil{return 0,e}
 s:=Sourced{Source:c.Source,Record:c.record}
 if len(c.IncomingSources)>0{s.Filenames=c.IncomingSources[0].Files;if s.Record.URL==""{s.Record.URL=c.IncomingSources[0].URL}}
 return applyDogMergePlan(ctx,tx,c,d,plan,s)
}

// Shared merge implementation for direct and per-candidate conflict review.
// The caller has validated the plan under the indexing lock; consolidation
// rechecks it again after locking the affected jobs.
func applyDogMergePlan(ctx context.Context,tx *sql.Tx,c reviewItem,d Dog,plan dogMergePlan,s Sourced)(int64,error){
 if !plan.Allowed{return 0,errReviewInvalid}
 if plan.Donor.ID!=0{if e:=consolidateReviewDogs(ctx,tx,d,plan.Donor,c);e!=nil{return 0,e}}
 id,e:=storeRecord(ctx,tx,s.Source,s.Record,d.ID);if e!=nil{return 0,e}
 if id!=d.ID{return 0,errReviewInvalid}
 if e=saveSourceLocations(ctx,tx,id,s,"record");e!=nil{return 0,e}
 for _,p:=range []struct{ref *Ref;role string;current,donor *int64}{{s.Record.Sire,"sire",d.SireID,plan.Donor.SireID},{s.Record.Dam,"dam",d.DamID,plan.Donor.DamID}}{
  if p.ref==nil{continue}
  if p.current!=nil&&p.donor!=nil&&*p.current!=*p.donor{
   // Record the alternative source link as a review rather than
   // altering the selected dog's established parent.
   if e=conflict(ctx,tx,id,s.Source,s.Record.ID,"conflicting "+p.role,*p.ref);e!=nil{return 0,e}
   continue
  }
  parent,e:=addParent(ctx,tx,id,p.ref,p.role,s.Source,s.Record.ID);if e!=nil{return 0,e}
  if parent!=0{if e=saveSourceLocations(ctx,tx,parent,s,p.role);e!=nil{return 0,e}}
 }
 return id,invalidateAncestorSearch(ctx,tx,id)
}
