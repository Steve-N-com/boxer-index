package main

// Manual evidence travels from the user's clipboard to a bounded parser.
// It is never executed, rendered as HTML, fetched by the application, or
// stored verbatim. Existing identity and relationship checks remain in force.
import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 stdhtml "html"
 "net/http"
 "net/url"
 "sort"
 "strings"
 "time"

 "golang.org/x/net/html"
)

const manualMaxPaste=2<<20

type manualQuery struct {
 ID int64 `json:"id"`
 JobID int64 `json:"job_id"`
 Run int64 `json:"run"`
 Depth int `json:"depth"`
 RootID int64 `json:"root_id"`
 DogID int64 `json:"dog_id"`
 Name string `json:"name"`
 Direction string `json:"direction"`
 Directions []string `json:"directions,omitempty"`
 NeededDirections []string `json:"needed_directions,omitempty"`
 NeededReason string `json:"needed_reason,omitempty"`
 TaskCount int `json:"task_count,omitempty"`
 CoveredCount int `json:"covered_count,omitempty"`
 Coverage string `json:"coverage,omitempty"`
 Source string `json:"source"`
 Reason string `json:"reason"`
 Links []string `json:"links"`
 State string `json:"state"`
 Updated time.Time `json:"updated_at"`
}

const manualCols="m.id,m.job_id,m.run,m.depth,m.root_id,m.dog_id,d.name,m.direction,m.source,m.reason,m.links,m.state,m.updated_at,m.coverage"

func manualSupported(source string)bool{
 switch source{case sccSource,afSource,afExhibitionSource,cediaSource:return true}
 return false
}
func manualLinks(ctx context.Context,q querier,s *PublicRegistry,d Dog,ids map[string]map[string]bool)[]string{
 var links []string
 switch s.Info.ID{
 case sccSource:
  for id:=range ids[sccSource]{if link:=sccManualProfileURL(id);link!=""{links=append(links,link)}}
  sort.Strings(links)
  if seed,e:=sccSeed(ctx,q,d.ID);e==nil&&sccSlug.MatchString(seed){links=append(links,sccOrigin+sccDogPath+seed)}
  links=append(links,sccOrigin+sccSearchPath)
 case afSource:
  links=append(links,afOrigin+afStuds,afOrigin+afLitters+"?type=portee",afOrigin+afLitters+"?type=saillie")
  links=append(links,s.afExtraURLs...)
 case cediaSource,afExhibitionSource:
  links=append(links,s.exhibitionURLs...);links=append(links,s.archiveURLs...)
 }
 out:=[]string{};seen:=map[string]bool{}
 for _,link:=range links{if safeSourceURL(link)!=""&&!seen[link]{out=append(out,link);seen[link]=true}}
 return out
}
type manualFailure struct{reason string;links []string}
type manualPageError struct{location string;err error}
func (e *manualPageError) Error()string{return e.err.Error()}
func (e *manualPageError) Unwrap()error{return e.err}
func manualActionable(err error)bool{
 if err==nil{return false}
 if group,ok:=err.(interface{Unwrap() []error});ok{for _,part:=range group.Unwrap(){if manualActionable(part){return true}};return false}
 return err.Error()!="exhibition archive search incomplete; remaining pages on later lookups"
}
func manualFailedLinks(err error,links []string)[]string{
 var page *manualPageError
 if errors.As(err,&page)&&safeSourceURL(page.location)!=""{
  out:=[]string{page.location}
  for _,link:=range links{if link!=page.location{out=append(out,link)}}
  return out
 }
 return links
}
func pendingManual(ctx context.Context,q querier,j Job,source string)(string,bool,error){
 var reason,state string
 e:=q.QueryRowContext(ctx,`SELECT reason,state FROM manual_queries WHERE root_id=$1 AND dog_id=$2 AND direction=$3 AND source=$4 AND (state='pending' OR job_id=$5)`,j.RootID,j.DogID,j.Direction,source,j.ID).Scan(&reason,&state)
 if errors.Is(e,sql.ErrNoRows){return "",false,nil}
 if e!=nil{return "",false,e}
 if state!="pending"{return "",true,nil}
 return reason,true,nil
}
func saveManualFailures(ctx context.Context,q querier,j Job,failures map[string]manualFailure)error{
 for source,f:=range failures{
  reason:=f.reason
  if chars:=[]rune(reason);len(chars)>800{reason=string(chars[:800])}
  _,e:=q.ExecContext(ctx,`INSERT INTO manual_queries(root_id,dog_id,job_id,run,depth,direction,source,reason,links)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)
 ON CONFLICT(root_id,dog_id,direction,source) DO UPDATE SET job_id=EXCLUDED.job_id,run=EXCLUDED.run,depth=EXCLUDED.depth,reason=EXCLUDED.reason,links=CASE WHEN manual_queries.state='pending' THEN manual_queries.links ELSE EXCLUDED.links END,state='pending',updated_at=now()
 WHERE manual_queries.state='pending' OR manual_queries.job_id<>EXCLUDED.job_id`,j.RootID,j.DogID,j.ID,j.Run,j.Depth,j.Direction,source,reason,string(jsonBytes(f.links)))
  if e!=nil{return e}
 }
 return nil
}
func scanManual(s interface{Scan(...any)error})(manualQuery,error){
 var m manualQuery;var links []byte
 e:=s.Scan(&m.ID,&m.JobID,&m.Run,&m.Depth,&m.RootID,&m.DogID,&m.Name,&m.Direction,&m.Source,&m.Reason,&links,&m.State,&m.Updated,&m.Coverage)
 if e==nil{e=json.Unmarshal(links,&m.Links)}
 if e==nil&&m.Source==sccSource{
  // Existing queued tasks may contain the older short profile route.
  // Normalize only recognised profile links; retain search or other evidence.
  seen:=map[string]bool{}
  normalized:=[]string{}
  for _,link:=range m.Links{
   if id:=sccManualProfileID(link);id!=""{link=sccManualProfileURL(id)}
   if !seen[link]{normalized=append(normalized,link);seen[link]=true}
  }
  m.Links=normalized
 }
 return m,e
}
func manualByID(ctx context.Context,q querier,id int64)(manualQuery,error){
 return scanManual(q.QueryRowContext(ctx,"SELECT "+manualCols+" FROM manual_query_coverage m JOIN dogs d ON d.id=m.dog_id WHERE m.id=$1",id))
}
func (a App) manualList(w http.ResponseWriter,r *http.Request){
 p,e:=parsePage(r,50);if e!=nil{problem(w,400,e.Error());return}
 ctx:=r.Context()
 tx,e:=a.DB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true});if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 // Apply coverage before pagination and grouping. Groups with at least
 // one uncovered request remain visible. Retain covered members in the
 // internal group so optional imports and all original indexing scopes survive.
 includeCovered:=r.URL.Query().Get("include_covered")=="true"
 var total int64
 if e=tx.QueryRowContext(ctx,"SELECT count(DISTINCT (dog_id,source)) FROM manual_query_coverage WHERE state='pending' AND ($1 OR coverage='')",includeCovered).Scan(&total);e!=nil{a.fail(w,e);return}
 page:=newPage[manualQuery](p,total)
 rows,e:=tx.QueryContext(ctx,"WITH grouped AS (SELECT dog_id,source,min(updated_at) oldest,min(id) first_id FROM manual_query_coverage WHERE state='pending' AND ($3 OR coverage='') GROUP BY dog_id,source ORDER BY oldest,first_id LIMIT $1 OFFSET $2) SELECT "+manualCols+" FROM grouped g JOIN manual_query_coverage m ON m.dog_id=g.dog_id AND m.source=g.source JOIN dogs d ON d.id=m.dog_id WHERE m.state='pending' ORDER BY g.oldest,g.first_id,m.id",page.PageSize,page.offset(),includeCovered)
 if e!=nil{a.fail(w,e);return}
 var members []manualQuery
 for rows.Next(){
  m,e:=scanManual(rows);if e!=nil{rows.Close();a.fail(w,e);return}
  if len(members)>0&&(members[0].DogID!=m.DogID||members[0].Source!=m.Source){page.Items=append(page.Items,manualGroupSummary(members));members=nil}
  members=append(members,m)
 }
 if len(members)>0{page.Items=append(page.Items,manualGroupSummary(members))}
 e=rows.Err();rows.Close();if e!=nil{a.fail(w,e);return}
 if e=tx.Commit();e!=nil{a.fail(w,e);return};writePage(w,p,page)
}
func (a App) manualDetail(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return};ctx:=r.Context()
 task,e:=manualByID(ctx,a.DB,id);if e!=nil{a.fail(w,e);return}
 members,e:=manualGroupMembers(ctx,a.DB,task);if e!=nil{a.fail(w,e);return}
 if len(members)>0{task=manualGroupSummary(members)}
 dog,e:=dogByID(ctx,a.DB,task.DogID);if e!=nil{a.fail(w,e);return}
 ready:=false
 if task.Source==sccSource{
  ids,err:=sourceIDs(ctx,a.DB,dog.ID);if err!=nil{a.fail(w,err);return}
  for _,link:=range task.Links{if id:=sccManualProfileID(link);id!=""&&ids[sccSource][id]{ready=true;break}}
 }
 writeJSON(w,200,map[string]any{"task":task,"dog":dog,"ready_for_offspring":ready})
}

type manualPage struct{
 Text string `json:"text"`
 HTML string `json:"html"`
}

type manualInput struct{
 URL string `json:"url"`
 Text string `json:"text"`
 HTML string `json:"html"`
 Mode string `json:"mode"`
 ParentSex string `json:"parent_sex,omitempty"`
 ConfirmIdentity bool `json:"confirm_identity,omitempty"`
 Pedigree *manualPage `json:"pedigree,omitempty"`
 Descendants *manualPage `json:"descendants,omitempty"`
 Token string `json:"token,omitempty"`
 Finish bool `json:"finish"`
}
type manualPreview struct{
 Profiles []Record `json:"profiles"`
 Children []Record `json:"children"`
 Ancestors []manualAncestor `json:"ancestors,omitempty"`
 Warnings []string `json:"warnings,omitempty"`
 SkippedSections []string `json:"skipped_sections,omitempty"`
 Token string `json:"token"`
}

func manualURL(source,raw string)(string,error){
 raw=strings.TrimSpace(raw)
 if source==sccSource{
  if id:=sccManualProfileID(raw);id!=""{return sccManualProfileURL(id),nil}
  return "",errors.New("Paste the actual Centrale Canine LOF Select dog profile URL: https://www.centrale-canine.fr/lofselect/chien/<name>-<id> or https://www.centrale-canine.fr/lofselect/chien-ws/<id>, not the search page or an external link.")
 }else if source==afSource{
  u,e:=url.Parse(raw)
  if e==nil&&u.Scheme=="https"&&u.Host=="www.afboxer.com"&&u.User==nil&&u.Fragment==""&&u.Opaque==""&&!u.ForceQuery&&u.RawPath==""{
   q,err:=url.ParseQuery(u.RawQuery)
   if err==nil{
    if u.Path==afStuds&&len(q)==0{return u.String(),nil}
    if u.Path==afLitters&&len(q)==1&&len(q["type"])==1&&(q.Get("type")=="portee"||q.Get("type")=="saillie"){return u.String(),nil}
    if afExtraPath.MatchString(u.Path)&&len(q)==0{return u.String(),nil}
   }
  }
 }else if source==afExhibitionSource||source==cediaSource{
  if u,e:=exhibitionURL(source,raw);e==nil{return u.String(),nil}
 }
 return "",errors.New("Paste the actual supported dog profile or catalogue page URL, not a search, archive index, or external link.")
}

func manualLines(text string)[]string{
 text=strings.ReplaceAll(strings.ReplaceAll(text,"\r\n","\n"),"\r","\n")
 var lines []string
 for _,l:=range strings.Split(text,"\n"){if l=strings.TrimSpace(l);l!=""{lines=append(lines,l)}}
 return lines
}
func manualSCCProfile(in manualInput,d Dog,location string)(Record,error){
 id:=sccManualProfileID(location)
 if in.HTML!="" && !strings.Contains(strings.ToLower(in.Text),"générations") && !strings.Contains(strings.ToLower(in.Text),"descendance"){
  if doc,e:=html.Parse(strings.NewReader(in.HTML));e==nil{
   if rec,e:=sccManualProfile(doc,id);e==nil{return rec,nil}
  }
 }
 // Plain clipboard text loses the heading markup. Use only a line
 // matching the selected dog as the heading and explicit French labels.
 lines:=manualLines(in.Text)
 var b strings.Builder;active:=false
 for _,line:=range lines{
  if !active{
   if normalize(line)!=normalize(d.Name){continue}
   active=true;b.WriteString("<h1>"+stdhtml.EscapeString(line)+"</h1>");continue
  }
  if manualSCCSection(line){break}
  // The full page displays a plain French colour label immediately after the breed.
  if strings.EqualFold(line,"Fauve")||strings.EqualFold(line,"Bringé")||strings.EqualFold(line,"Blanc"){b.WriteString("<p>Robe</p>")}
  for _,cell:=range strings.Split(line,"\t"){
   b.WriteString("<p>"+stdhtml.EscapeString(strings.TrimSpace(cell))+"</p>")
  }
 }
 if !active&&in.HTML!=""{if rich,err:=html.Parse(strings.NewReader(in.HTML));err==nil{if rec,e:=sccManualProfile(rich,id);e==nil{return rec,nil}}}
 if !active{return Record{},errors.New("The selected dog's name was not found on the copied profile. Copy the full profile, including its name, Boxer breed, LOF, and Père/Mère labels.")}
 doc,e:=html.Parse(strings.NewReader(b.String()));if e!=nil{return Record{},e}
 rec,e:=sccManualProfile(doc,id)
 if e!=nil&&in.HTML!=""{if rich,err:=html.Parse(strings.NewReader(in.HTML));err==nil{return sccManualProfile(rich,id)}}
 return rec,e
}

// The complete plain-text paste often loses the sex icon next to the dog
// heading. Read only explicit accessible labels from that same named heading
// in the rich clipboard; do not infer sex from the name, LOF number or mate.
var errManualSexConflict=errors.New("The selected sex disagrees with the copied profile or indexed sex. Verify the dog before importing.")

func manualSCCProfileSex(in manualInput,rec *Record)error{
 sex:=rec.Sex
 accept:=func(value string)error{
  if value==""{return nil}
  if sex!=""&&sex!=value{return errManualSexConflict}
  sex=value;return nil
 }
 if in.HTML!=""{
  if doc,e:=html.Parse(strings.NewReader(in.HTML));e==nil{
   for _,heading:=range nodes(doc,func(n *html.Node)bool{return n.Data=="h1"&&normalize(nodeText(n))==normalize(rec.Name)}){
    for _,icon:=range nodes(heading,func(n *html.Node)bool{return n.Type==html.ElementNode}){
     for _,key:=range []string{"alt","aria-label","title"}{
      if e:=accept(sccSex(attr(icon,key)));e!=nil{return e}
     }
    }
   }
   // Some copies place the accessible sex label outside the heading.
   // Use a rich profile only when its identity corroborates the plain text.
   if rich,e:=sccManualProfile(doc,rec.ID);e==nil&&normalize(rich.Name)==normalize(rec.Name)&&
    (rec.DOB!=""&&rec.DOB==rich.DOB||registrationKey(rec.Ref)!=""&&registrationKey(rec.Ref)==registrationKey(rich.Ref))&&compatible(Dog{DOB:rec.DOB},rich.Ref)&&(registrationKey(rec.Ref)==""||registrationKey(rich.Ref)==""||registrationKey(rec.Ref)==registrationKey(rich.Ref)){
    if e:=accept(rich.Sex);e!=nil{return e}
   }
  }
 }
 if e:=accept(in.ParentSex);e!=nil{return e}
 rec.Sex=sex
 return nil
}

// Browser table clipboard text preserves columns as tabs. For AFBoxer
// label/value pairs also accept labels and values on separate lines.
// Never split a dog name on spaces or infer unnamed puppies.
func manualAFDoc(text,location string)(*html.Node,error){
 lines:=manualLines(text)
 var b strings.Builder;b.WriteString("<table>")
 for i:=0;i<len(lines);i++{
  cells:=strings.Split(lines[i],"\t")
  if len(cells)==1&&location!=afOrigin+afStuds{
   switch afLabel(cells[0]){
   case "etalon","lice","peredeletalon","meredeletalon","peredelalice","meredelalice":
    if i+1<len(lines)&&!strings.Contains(lines[i+1],"\t"){i++;cells=append(cells,lines[i])}
   }
  }
  b.WriteString("<tr>")
  for _,c:=range cells{b.WriteString("<td>"+stdhtml.EscapeString(strings.TrimSpace(c))+"</td>")}
  b.WriteString("</tr>")
 }
 b.WriteString("</table>")
 return html.Parse(strings.NewReader(b.String()))
}

func manualRows(in manualInput,parent Record)([]Sourced,error){
 // A copied descendants table can contain only the current page. The
 // user may submit subsequent pages without completing the task.
 parse:=func(doc *html.Node)([]Sourced,error){
  if len(nodes(doc,func(n *html.Node)bool{return n.Data=="table"}))!=1{return nil,errors.New("Copy only the named descendants table, including its column headers.")}
  if _,e:=sccResultCount(doc,true);e!=nil{
   count:=0
   for _,row:=range nodes(doc,func(n *html.Node)bool{return n.Data=="tr"}){if len(nodes(row,func(n *html.Node)bool{return n.Data=="td"}))>0{count++}}
   body:=tag(doc,"body");if body==nil{return nil,e}
   p:=&html.Node{Type:html.ElementNode,Data:"p"};p.AppendChild(&html.Node{Type:html.TextNode,Data:fmt.Sprintf("%d descendants",count)});body.AppendChild(p)
  }
  refs,e:=sccRowsPage(doc,true,true);if e!=nil{return nil,e}
  for _,ref:=range refs{if registrationKey(ref)==""&&ref.ID==""{return nil,errors.New("An offspring has no explicit identity.")}}
  return sccOffspringRows(refs,parent)
 }
 if in.HTML!=""{
  if doc,e:=html.Parse(strings.NewReader(in.HTML));e==nil{
   var combined []Sourced
   for _,table:=range nodes(doc,func(n *html.Node)bool{return n.Data=="table"}){
    hasName,hasLOF:=false,false
    for _,h:=range nodes(table,func(n *html.Node)bool{return n.Data=="th"}){switch sccLabel(nodeText(h)){case "nom","nom du chien":hasName=true;case "numéro lof","n° lof","lof":hasLOF=true}}
    if !hasName||!hasLOF{continue}
    var markup strings.Builder
    if err:=html.Render(&markup,table);err!=nil{return nil,err}
    isolated,err:=html.Parse(strings.NewReader(markup.String()));if err!=nil{return nil,err}
    rows,err:=parse(isolated);if err!=nil{return nil,err}
    combined=append(combined,rows...)
   }
   if len(combined)>0{return combined,nil}
  }
 }
 var b strings.Builder;b.WriteString("<table>")
 header:=false
 for _,line:=range manualLines(in.Text){
  if strings.HasPrefix(strings.ToLower(line),"bilan de santé des descendants"){break}
  cells:=strings.Split(line,"\t")
  if len(cells)<2{if header{break};continue}
  if !header{
   hasName,hasLOF:=false,false;for _,c:=range cells{switch sccLabel(c){case "nom","nom du chien":hasName=true;case "numéro lof","n° lof","lof":hasLOF=true}}
   if !hasName||!hasLOF{continue}
  }
  b.WriteString("<tr>");tagName:="td";if !header{tagName="th";header=true}
  for _,c:=range cells{b.WriteString("<"+tagName+">"+stdhtml.EscapeString(strings.TrimSpace(c))+"</"+tagName+">")}
  b.WriteString("</tr>")
 }
 b.WriteString("</table>")
 if !header{return nil,errors.New("No named puppies were copied. The litter counts and health table list mating partners, not offspring. Open or expand each litter in Descendance and copy its named puppy list with Nom and Numéro LOF.")}
 doc,e:=html.Parse(strings.NewReader(b.String()));if e!=nil{return nil,e}
 return parse(doc)
}

// A manual confirmation must never claim a LOF Select profile that is
// already linked to a different canonical dog. Check under the same database
// lock as preview/save, before accepting any related offspring or ancestors.
func manualSCCProfileOwnedElsewhere(ctx context.Context,q querier,source,raw string,dogID int64)(bool,error){
 if source!=sccSource{return false,nil}
 id:=sccManualProfileID(raw)
 if id==""{return false,nil}
 var other bool
 err:=q.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM observations WHERE source=$1 AND source_id=$2 AND dog_id<>$3)",source,id,dogID).Scan(&other)
 return other,err
}

// A manually selected dog can have a foreign studbook number while LOF
// Select publishes neither a French registration nor a usable birth date.
// In that case the user may confirm the exact-name profile explicitly.
// This is not an automatic name-only match: no registration or date is
// invented, and resolution still rejects source IDs belonging to another dog.
func manualSCCSelect(d Dog,rec Record,ids map[string]map[string]bool,confirmed bool)([]Sourced,string,error){
 if !poCompatible(d,rec.Ref){return nil,"",errors.New("The profile contradicts an existing registration, date or sex.")}
 candidates:=[]Sourced{{Source:sccSource,Record:rec}}
 selected,_:=exactCandidates(d,candidates,ids)
 noLOF:=registrationKey(rec.Ref)==""
 needsConfirmation:=noLOF&&!ids[sccSource][rec.ID]&&(rec.DOB==""||len(selected)!=1)
 if needsConfirmation{
  if !sameName(d,rec.Ref){return nil,"",errors.New("The pasted profile name does not match the selected dog.")}
  if !confirmed{return nil,"",errors.New("LOF Select does not provide enough registration or birth-date information. Confirm that the page belongs to the selected dog using the checkbox, then preview again.")}
  return candidates,"No published LOF number and insufficient independent identity evidence: your confirmation and the matching name allow this profile to be linked. Check all relationships before saving.",nil
 }
 if len(selected)!=1{return nil,"",errors.New("The pasted profile does not match the selected dog by its known identity.")}
 return selected,"",nil
}

func manualParse(task manualQuery,d Dog,ids map[string]map[string]bool,in manualInput,allowChildren bool, maxAncestors int)(manualPreview,error){
 out:=manualPreview{Profiles:[]Record{},Children:[]Record{}}
 if in.ParentSex!=""{
  if task.Source!=sccSource||in.ParentSex!="M"&&in.ParentSex!="F"{return out,errors.New("Select Male or Female for the selected dog.")}
  if d.Sex!=""&&d.Sex!=in.ParentSex{return out,errManualSexConflict}
 }
 if in.Mode=="combined"{return manualCombined(task,d,ids,in,allowChildren,maxAncestors)}
 if in.Pedigree!=nil||in.Descendants!=nil{return out,errors.New("Choose the combined mode for separate pedigree and descendants fields.")}
 if len(in.Text)+len(in.HTML)>manualMaxPaste || strings.TrimSpace(in.Text)==""&&strings.TrimSpace(in.HTML)==""{return out,errors.New("Paste visible page content (maximum 2 MB).")}
 location,e:=manualURL(task.Source,in.URL);if e!=nil{return out,e}
 var profiles []Sourced;children:=map[string][]Sourced{}
 if task.Source==sccSource{
  switch in.Mode{
  case "profile":
   rec,e:=manualSCCProfile(in,d,location);if e!=nil{return out,e}
   if e=manualSCCProfileSex(in,&rec);e!=nil{return out,e}
   chart,warning,err:=manualSCCChart(in.Text,&rec);if err!=nil{return out,err}
   if warning!=""{out.Warnings=append(out.Warnings,warning)}
   for _,entry:=range chart{if maxAncestors<0||manualAncestorDepth(entry.Position)<=maxAncestors{out.Ancestors=append(out.Ancestors,entry)}}
   selected,identityWarning,err:=manualSCCSelect(d,rec,ids,in.ConfirmIdentity);if err!=nil{return out,err}
   profiles=selected
   if identityWarning!=""{out.Warnings=append(out.Warnings,identityWarning)}
  case "offspring":
   if !allowChildren{return out,errors.New("Offspring indexing is not enabled at this generation.")}
   id:=sccManualProfileID(location)
   verified:=ids[sccSource][id]
   fullPage:=false
   for _,line:=range manualLines(in.Text){if strings.HasPrefix(strings.ToLower(line),"descendance")||strings.HasSuffix(strings.ToLower(line)," - descendance"){fullPage=true;break}}
   if !verified&&!fullPage{return out,errors.New("Paste and save the selected dog's profile first to verify this URL, or paste the full Descendance page including the profile and named puppies.")}

   parent:=Record{Ref:Ref{ID:id,Name:d.Name,Sex:d.Sex,DOB:d.DOB},URL:location}
   if parent.Sex==""{parent.Sex=in.ParentSex}
   for _,reg:=range d.Registrations{if normalize(reg.Registry)=="lof"{parent.Registry,parent.Registration=reg.Registry,reg.Registration;break}}
   if fullPage {
    rec,err:=manualSCCProfile(in,d,location);if err!=nil{return out,err}
    if err=manualSCCProfileSex(in,&rec);err!=nil{return out,err}
    candidates,identityWarning,err:=manualSCCSelect(d,rec,ids,in.ConfirmIdentity);if err!=nil{return out,err}
    if identityWarning!=""{out.Warnings=append(out.Warnings,identityWarning)}
    if rec.Sex==""{rec.Sex=d.Sex}
    parent=rec
    profiles=candidates
   }
   rows,warnings,e:=manualSCCCards(in.Text,parent);if e!=nil{return out,e}
   if len(rows)==0{rows,e=manualRows(in,parent);if e!=nil{return out,e}}
   out.Warnings=append(out.Warnings,warnings...)
   children[""]=rows
  default:return out,errors.New("Choose profile or offspring.")
  }
 }else{
  var records []Record
  parser:=func(doc *html.Node)([]Record,error){
   switch task.Source{
   case afSource:if location==afOrigin+afStuds{return afStudRecords(doc,location)};return afLitterRecords(doc,location)
   case afExhibitionSource:return afExhibitionRecords(doc,location)
   case cediaSource:return cediaRecords(doc,location)
   }
   return nil,errors.New("Manual parsing is not available for this source.")
  }
  if in.HTML!=""{if doc,err:=html.Parse(strings.NewReader(in.HTML));err==nil{records,e=parser(doc)}else{e=err}}
  if len(records)==0{
   doc,err:=manualAFDoc(in.Text,location);if err!=nil{return out,err}
   records,e=parser(doc)
  }
  if e!=nil{return out,e}
  var dest map[string][]Sourced;if allowChildren{dest=children}
  if task.Source==afSource{profiles,e=afSelect(d,ids,records,dest,true)}else{profiles,e=exhibitionSelect(task.Source,d,ids,records,dest,true)}
  if e!=nil{return out,e}
 }
 for _,p:=range profiles{out.Profiles=append(out.Profiles,p.Record)}
 seen:=map[string]bool{}
 for _,list:=range children{for _,item:=range list{
  key:=string(jsonBytes(item.Record));if !seen[key]{seen[key]=true;out.Children=append(out.Children,item.Record)}
 }}
 sort.Slice(out.Profiles,func(i,j int)bool{return string(jsonBytes(out.Profiles[i]))<string(jsonBytes(out.Profiles[j]))})
 sort.Slice(out.Children,func(i,j int)bool{return string(jsonBytes(out.Children[i]))<string(jsonBytes(out.Children[j]))})
 if len(out.Profiles)+len(out.Children)==0{return out,errors.New("No identifiable records for this dog found in the copied page. Check the URL and paste the relevant profile or table; dismiss the task if the dog is absent.")}
 if len(out.Profiles)+len(out.Children)>1000{return out,errors.New("Too many matching records; paste one page at a time.")}
 out.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{task.ID,task.JobID,task.Source,task.Direction,d,out,in.Mode,in.ParentSex,in.ConfirmIdentity,allowChildren,maxAncestors,in.Finish})))
 return out,nil
}

func (a App) manualSubmit(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 var in manualInput;if !decode(w,r,&in){return}
 ctx:=r.Context()
 tx,e:=a.DB.BeginTx(ctx,nil);if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 if e=lock(ctx,tx);e!=nil{a.fail(w,e);return}
 task,e:=manualByID(ctx,tx,id);if e!=nil{a.fail(w,e);return}
 if task.State!="pending"{problem(w,409,"This manual task is no longer pending.");return}
 members,e:=manualGroupMembers(ctx,tx,task);if e!=nil{a.fail(w,e);return}
 scopes,e:=activeManualScopes(ctx,tx,members);if e!=nil{a.fail(w,e);return}
 if len(scopes)==0{problem(w,409,"The indexing runs changed or were cancelled. Refresh a root and wait for its current manual task, or dismiss this query.");return}
 task=manualGroupSummary(members)
 dog,e:=dogByID(ctx,tx,task.DogID);if e!=nil{a.fail(w,e);return}
 ids,e:=sourceIDs(ctx,tx,dog.ID);if e!=nil{a.fail(w,e);return}
 other,e:=manualSCCProfileOwnedElsewhere(ctx,tx,task.Source,in.URL,dog.ID);if e!=nil{a.fail(w,e);return}
 if other{problem(w,409,"This LOF Select profile is already linked to another dog. Check the URL and review the existing identities.");return}
 saveUp,saveDown,maxAncestors:=manualGroupPlan(scopes,in)
 preview,e:=manualParse(task,dog,ids,in,saveDown,maxAncestors);if e!=nil{problem(w,400,e.Error());return}
 // A new or changed underlying task requires a fresh preview.
 preview.Token=fmt.Sprintf("%x",sha256.Sum256(jsonBytes([]any{preview.Token,members,scopes})))
 if in.Token==""{writeJSON(w,200,preview);return}
 if in.Token!=preview.Token{problem(w,409,"The preview changed. Preview the pasted content again before saving.");return}
 saveUp,saveDown=manualAcceptedDirections(preview,saveUp,saveDown)
 saved,review,e:=saveManualPreview(ctx,tx,task,dog,preview,saveUp,saveDown,scopes)
 if e!=nil{a.fail(w,e);return}
 // Retain the verified actual page URL so the next pasted table can
 // use the same profile without asking the user to enter it again.
 links:=task.Links
 if location,err:=manualURL(task.Source,in.URL);err==nil{
  links=[]string{location};for _,link:=range task.Links{if link!=location{links=append(links,link)}}
 }
 finished:=in.Finish
 for _,member:=range members{
  state:="pending"
  if manualGroupCompleted(member,in,preview){state="done"}else{finished=false}
  if _,e=tx.ExecContext(ctx,"UPDATE manual_queries SET state=$2,links=$3::jsonb,updated_at=now() WHERE id=$1 AND state='pending'",member.ID,state,string(jsonBytes(links)));e!=nil{a.fail(w,e);return}
 }
 // Finish the actionable work without deleting or closing unsupplied,
 // already-covered requests. They can still be opened explicitly later,
 // or reappear if coverage changes.
 actionableFinished:=false
 if in.Finish&&len(preview.SkippedSections)==0{
  e=tx.QueryRowContext(ctx,"SELECT NOT EXISTS(SELECT 1 FROM manual_query_coverage WHERE dog_id=$1 AND source=$2 AND state='pending' AND coverage='')",task.DogID,task.Source).Scan(&actionableFinished)
  if e!=nil{a.fail(w,e);return}
 }
 if e=tx.Commit();e!=nil{a.fail(w,e);return}
 logger(ctx).Info("manual query evidence saved","manual_id",id,"source",task.Source,"records",saved,"review",review,"finished",finished)
 writeJSON(w,200,map[string]any{"saved":saved,"review":review,"finished":finished,"actionable_finished":actionableFinished,"skipped_sections":preview.SkippedSections})
}
func (a App) manualDismiss(w http.ResponseWriter,r *http.Request){
 id,ok:=pathID(w,r);if !ok{return}
 var in struct{};if !decode(w,r,&in){return}
 ctx:=r.Context()
 tx,e:=a.DB.BeginTx(ctx,nil);if e!=nil{a.fail(w,e);return};defer tx.Rollback()
 if e=lock(ctx,tx);e!=nil{a.fail(w,e);return}
 task,e:=manualByID(ctx,tx,id);if e!=nil{a.fail(w,e);return}
 if task.State!="pending"{problem(w,409,"This manual task is no longer pending.");return}
 res,e:=tx.ExecContext(ctx,"UPDATE manual_queries SET state='dismissed',updated_at=now() WHERE dog_id=$1 AND source=$2 AND state='pending'",task.DogID,task.Source)
 if e!=nil{a.fail(w,e);return};n,e:=res.RowsAffected();if e!=nil{a.fail(w,e);return}
 if n==0{problem(w,409,"This task is no longer pending.");return}
 if e=tx.Commit();e!=nil{a.fail(w,e);return};writeJSON(w,200,map[string]bool{"ok":true})
}

// Save selected evidence through the same conflict, identity and provenance
// checks for both queued and standalone manual imports. Only a queued task
// may schedule follow-up work.
func saveManualPreview(ctx context.Context,tx *sql.Tx,task manualQuery,dog Dog,preview manualPreview,saveUp,saveDown bool,scopes []manualScope)(int,int,error){
 var e error
 saved,review:=0,0
 for _,rec:=range preview.Profiles{
  _,e=storeRecord(ctx,tx,task.Source,rec,dog.ID)
  if errors.Is(e,errConflict){
   if e=conflict(ctx,tx,dog.ID,task.Source,rec.ID,"conflicting manual dog identity",rec);e!=nil{return saved,review,e}
   review++;continue
  }
  if e!=nil{return saved,review,e}
  saved++
  item:=Sourced{Source:task.Source,Record:rec}
  if e=saveSourceLocations(ctx,tx,dog.ID,item,"record");e!=nil{return saved,review,e}
  if saveUp&&len(preview.Ancestors)>0{
   canonical:=map[int]int64{1:dog.ID}
   for _,entry:=range preview.Ancestors{
    child:=canonical[entry.Position/2];if child==0{continue}
    role:="sire";if entry.Position%2==1{role="dam"}
    parent,err:=addParent(ctx,tx,child,&entry.Ref,role,task.Source,rec.ID);if err!=nil{return saved,review,err}
    if parent==0{review++;continue}
    canonical[entry.Position]=parent
    if e=saveSourceLocations(ctx,tx,parent,item,role);e!=nil{return saved,review,e}
    if e=enqueueManualAncestor(ctx,tx,scopes,parent,manualAncestorDepth(entry.Position));e!=nil{return saved,review,e}
    saved++
   }
  }else if saveUp{
   for _,p:=range []struct{ref *Ref;role string}{{rec.Sire,"sire"},{rec.Dam,"dam"}}{
    if p.ref==nil{continue}
    parent,err:=addParent(ctx,tx,dog.ID,p.ref,p.role,task.Source,rec.ID)
    if err!=nil{return saved,review,err}
    if parent==0{review++;continue}
    if e=saveSourceLocations(ctx,tx,parent,item,p.role);e!=nil{return saved,review,e}
    if e=enqueueManualAncestor(ctx,tx,scopes,parent,1);e!=nil{return saved,review,e}
   }
  }
 }
 dog,e=dogByID(ctx,tx,dog.ID);if e!=nil{return saved,review,e}
 ids,e:=sourceIDs(ctx,tx,dog.ID);if e!=nil{return saved,review,e}
 if saveDown{
  for _,rec:=range preview.Children{
   role:=""
   if rec.Sire!=nil&&matches(dog,*rec.Sire,task.Source,ids){role="sire"}
   if rec.Dam!=nil&&matches(dog,*rec.Dam,task.Source,ids){if role==""{role="dam"}else{role=""}}
   if role==""{
    if e=conflict(ctx,tx,dog.ID,task.Source,rec.ID,"unverified offspring relationship",rec);e!=nil{return saved,review,e}
    review++;continue
   }
   child,err:=storeRecord(ctx,tx,task.Source,rec,0)
   if errors.Is(err,errConflict){
    if e=conflict(ctx,tx,dog.ID,task.Source,rec.ID,"conflicting offspring identity",rec);e!=nil{return saved,review,e}
    review++;continue
   }
   if err!=nil{return saved,review,err}
   item:=Sourced{Source:task.Source,Record:rec}
   if e=saveSourceLocations(ctx,tx,child,item,"record");e!=nil{return saved,review,e}
   e=setParent(ctx,tx,child,dog.ID,role,task.Source,rec.ID,rec)
   if errors.Is(e,errConflict){review++;continue}
   if e!=nil{return saved,review,e}
   saved++
   if e=saveSourceLocations(ctx,tx,dog.ID,item,role);e!=nil{return saved,review,e}
   if task.Source==sccSource{
    mate,mateRole:=rec.Dam,"dam";if role=="dam"{mate,mateRole=rec.Sire,"sire"}
    if mate!=nil&&strings.HasPrefix(mate.ID,sccLitterPartnerPrefix){
     mateID,err:=addParent(ctx,tx,child,mate,mateRole,task.Source,rec.ID)
     if err!=nil{return saved,review,err}
     if mateID==0{review++}else if e=saveSourceLocations(ctx,tx,mateID,item,mateRole);e!=nil{return saved,review,e}
    }
   }
   if e=enqueueManualOffspring(ctx,tx,scopes,child);e!=nil{return saved,review,e}
  }
 }
 if e=invalidateAncestorSearch(ctx,tx,dog.ID);e!=nil{return saved,review,e}
 return saved,review,nil
}
