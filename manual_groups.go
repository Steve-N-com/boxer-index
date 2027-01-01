package main

import (
 "context"
 "database/sql"
 "strings"
)

// Group only the human work. The original rows remain independently bound
// to their indexing roots, runs, directions and depth limits.
type manualScope struct {
 Task manualQuery
 Root Root
}

func manualGroupSummary(members []manualQuery) manualQuery {
 first:=members[0]
 // Open a request that actually needs work when the group also contains
 // covered requests. Preserve every original row for optional imports.
 for _,m:=range members{if m.Coverage==""{first=m;break}}
 first.TaskCount=len(members)
 first.CoveredCount=0
 first.Coverage=""
 first.Directions=nil
 first.NeededDirections=nil
 first.NeededReason=""
 first.Links=nil
 var reasons,neededReasons,coverageReasons []string
 seenCoverage,needed:=map[string]bool{},map[string]bool{}
 dirs,links,seenReasons,seenNeededReasons:=map[string]bool{},map[string]bool{},map[string]bool{},map[string]bool{}
 for _,m:=range members{
  if m.Coverage!=""{
   first.CoveredCount++
   if !seenCoverage[m.Coverage]{seenCoverage[m.Coverage]=true;coverageReasons=append(coverageReasons,m.Coverage)}
  }else if !needed[m.Direction]{needed[m.Direction]=true;first.NeededDirections=append(first.NeededDirections,m.Direction)}
  if !dirs[m.Direction]{dirs[m.Direction]=true;first.Directions=append(first.Directions,m.Direction)}
  if m.Reason!=""&&!seenReasons[m.Reason]{seenReasons[m.Reason]=true;reasons=append(reasons,m.Reason)}
  if m.Coverage==""&&m.Reason!=""&&!seenNeededReasons[m.Reason]{seenNeededReasons[m.Reason]=true;neededReasons=append(neededReasons,m.Reason)}
  for _,link:=range m.Links{if !links[link]{links[link]=true;first.Links=append(first.Links,link)}}
  if m.Updated.Before(first.Updated){first.Updated=m.Updated}
 }
 first.Reason=strings.Join(reasons,"; ")
 first.NeededReason=strings.Join(neededReasons,"; ")
 if first.CoveredCount==first.TaskCount{first.Coverage=strings.Join(coverageReasons," ")}
 // Prefer an actual LOF Select dog profile over a search page.
 if first.Source==sccSource{
  for i,link:=range first.Links{
   if sccManualProfileID(link)!=""{
    copy(first.Links[1:i+1],first.Links[:i]);first.Links[0]=link
    break
   }
  }
 }
 return first
}

func manualGroupMembers(ctx context.Context,q querier,task manualQuery)([]manualQuery,error){
 rows,e:=q.QueryContext(ctx,"SELECT "+manualCols+" FROM manual_query_coverage m JOIN dogs d ON d.id=m.dog_id WHERE m.dog_id=$1 AND m.source=$2 AND m.state='pending' ORDER BY m.id",task.DogID,task.Source)
 if e!=nil{return nil,e}
 defer rows.Close()
 var members []manualQuery
 for rows.Next(){m,e:=scanManual(rows);if e!=nil{return nil,e};members=append(members,m)}
 return members,rows.Err()
}

func activeManualScopes(ctx context.Context,q querier,members []manualQuery)([]manualScope,error){
 var scopes []manualScope
 for _,m:=range members{
  root,e:=getRoot(ctx,q,m.RootID);if e!=nil{return nil,e}
  if !root.Enabled||root.Run!=m.Run{continue}
  var state string
  if e=q.QueryRowContext(ctx,"SELECT COALESCE((SELECT state FROM jobs WHERE id=$1),'obsolete')",m.JobID).Scan(&state);e!=nil{return nil,e}
  if state=="cancelled"||state=="obsolete"{continue}
  scopes=append(scopes,manualScope{Task:m,Root:root})
 }
 return scopes,nil
}

// Parse/import shared evidence once, with the largest requested ancestor
// depth. Scheduling below still obeys each individual root's smaller limit.
func manualGroupPlan(scopes []manualScope,in manualInput)(saveUp,saveDown bool,maxAncestors int){
 hasUp,hasDown:=false,false
 for _,scope:=range scopes{
  t,r:=scope.Task,scope.Root
  if ancestorDirection(t.Direction){
   hasUp=true
   if depthAllowed(t.Depth,r.AncestorLimit){
    saveUp=true
    remaining:=remainingAncestorDepth(r,Job{Depth:t.Depth})
    if remaining<0{maxAncestors=-1}else if maxAncestors>=0&&remaining>maxAncestors{maxAncestors=remaining}
   }
  }
  if t.Direction=="down"{
   hasDown=true
   if depthAllowed(t.Depth,r.OffspringLimit){saveDown=true}
  }
 }
 if in.Mode=="combined"{
  saveUp=manualPagePresent(in.Pedigree)&&(saveUp||!hasUp)
  saveDown=manualPagePresent(in.Descendants)&&(saveDown||!hasDown)
  if saveUp&&!hasUp{maxAncestors=-1}
 }
 return
}

func enqueueManualAncestor(ctx context.Context,tx *sql.Tx,scopes []manualScope,parent int64,generation int)error{
 for _,s:=range scopes{
  t,r:=s.Task,s.Root
  if !ancestorDirection(t.Direction)||!depthAllowed(t.Depth,r.AncestorLimit){continue}
  remaining:=remainingAncestorDepth(r,Job{Depth:t.Depth})
  if remaining>=0&&generation>remaining{continue}
  if e:=enqueue(ctx,tx,r,parent,t.Direction,t.Depth+generation);e!=nil{return e}
 }
 return nil
}

func enqueueManualOffspring(ctx context.Context,tx *sql.Tx,scopes []manualScope,child int64)error{
 for _,s:=range scopes{
  t,r:=s.Task,s.Root
  if t.Direction!="down"||!depthAllowed(t.Depth,r.OffspringLimit){continue}
  if e:=enqueue(ctx,tx,r,child,"down",t.Depth+1);e!=nil{return e}
  if r.OffspringAncestors{if e:=enqueue(ctx,tx,r,child,"up-offspring",0);e!=nil{return e}}
 }
 return nil
}

// An explicit finish only completes the corresponding supplied section.
// An omitted page remains pending, so a pedigree-only paste cannot swallow
// an outstanding offspring lookup. Listing sources retain their existing
// explicit completion behaviour.
func manualGroupCompleted(t manualQuery,in manualInput,p manualPreview)bool{
 if !in.Finish||len(p.SkippedSections)>0{return false}
 if t.Source!=sccSource{return true}
 pedigree:=in.Mode=="profile"||in.Mode=="combined"&&manualPagePresent(in.Pedigree)
 descendants:=in.Mode=="offspring"||in.Mode=="combined"&&manualPagePresent(in.Descendants)
 switch t.Direction{
 case "down":return descendants
 case "up","up-offspring":return pedigree
 default:return len(p.Profiles)>0
 }
}
