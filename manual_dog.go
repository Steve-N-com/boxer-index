package main

import (
 "net/http"
)

// Standalone imports are explicitly requested by the user for an existing
// canonical dog. They neither create indexing roots nor modify queued jobs.
func manualDogSource(w http.ResponseWriter,r *http.Request)(string,bool){
 source:=r.URL.Query().Get("source")
 if source==""{source=sccSource}
 if !manualSupported(source){problem(w,400,"Unsupported manual data source.");return "",false}
 return source,true
}

func (a App) manualDogDetail(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 source,ok:=manualDogSource(w,r);if !ok{return}
 ctx:=r.Context()
 dog,e:=dogByID(ctx,a.DB,id);if e!=nil{a.fail(w,e);return}
 ids,e:=sourceIDs(ctx,a.DB,id);if e!=nil{a.fail(w,e);return}
 // Prefer known source locations, but validate each location before using it
 // as a paste target. The public search links remain optional navigation.
 locations,e:=dogSourceLocations(ctx,a.DB,id);if e!=nil{a.fail(w,e);return}
 links:=[]string{}
 seen:=map[string]bool{}
 appendLink:=func(link string){if !seen[link]{links=append(links,link);seen[link]=true}}
 for _,loc:=range locations{
  if loc.Source!=source{continue}
  if source==sccSource&&!ids[source][sccManualProfileID(loc.Location)]{continue}
  if link,err:=manualURL(source,loc.Location);err==nil{appendLink(link)}
 }
 for _,link:=range manualLinks(ctx,a.DB,&PublicRegistry{Info:RegistryInfo{ID:source}},dog,ids){appendLink(link)}
 task:=manualQuery{DogID:id,Name:dog.Name,Source:source,State:"pending",Direction:"manual",Links:links}
 writeJSON(w,200,map[string]any{"task":task,"dog":dog,"standalone":true})
}

func (a App) manualDogSubmit(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 source,ok:=manualDogSource(w,r);if !ok{return}
 var in manualInput;if !decode(w,r,&in){return}
 ctx:=r.Context()
 tx,e:=a.DB.BeginTx(ctx,nil);if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 if e=lock(ctx,tx);e!=nil{a.fail(w,e);return}
 dog,e:=dogByID(ctx,tx,id);if e!=nil{a.fail(w,e);return}
 ids,e:=sourceIDs(ctx,tx,id);if e!=nil{a.fail(w,e);return}
 other,e:=manualSCCProfileOwnedElsewhere(ctx,tx,source,in.URL,id);if e!=nil{a.fail(w,e);return}
 if other{problem(w,409,"This LOF Select profile is already linked to another dog. Check the URL and review the existing identities.");return}
 task:=manualQuery{DogID:id,Name:dog.Name,Source:source,Direction:"manual"}
 saveUp,saveDown:=true,true
 if in.Mode=="combined"{saveUp=manualPagePresent(in.Pedigree);saveDown=manualPagePresent(in.Descendants)}
 preview,e:=manualParse(task,dog,ids,in,saveDown,-1);if e!=nil{problem(w,400,e.Error());return}
 if in.Token==""{writeJSON(w,200,preview);return}
 if in.Token!=preview.Token{problem(w,409,"The preview changed. Preview the pasted content again before saving.");return}
 saveUp,saveDown=manualAcceptedDirections(preview,saveUp,saveDown)
 saved,review,e:=saveManualPreview(ctx,tx,task,dog,preview,saveUp,saveDown,nil)
 if e!=nil{a.fail(w,e);return}
 if e=tx.Commit();e!=nil{a.fail(w,e);return}
 logger(ctx).Info("manual dog evidence saved","dog_id",id,"source",source,"records",saved,"review",review)
 writeJSON(w,200,map[string]any{"saved":saved,"review":review,"finished":in.Finish&&len(preview.SkippedSections)==0,"skipped_sections":preview.SkippedSections})
}
