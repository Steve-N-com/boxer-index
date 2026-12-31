package main

// Both UK sites expose ordinary JavaScript-enabled public search controls.
// Operate those controls through the existing isolated Chromium relay. Do
// not request undocumented APIs, scrape all pages or store people/health data.
import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var ukCount = regexp.MustCompile(`^([0-9][0-9,]*) (?:dogs?|results?)$`)
var councilCount = regexp.MustCompile(`^([0-9][0-9,]*) of [0-9][0-9,]* dogs?$`)

func ukExpectedCount(pattern *regexp.Regexp,text string)(int,error){
	return ukBoundedCount(pattern,text,100)
}

func ukBoundedCount(pattern *regexp.Regexp,text string,limit int)(int,error){
	m:=pattern.FindStringSubmatch(strings.TrimSpace(text))
	if len(m)!=2{return 0,errors.New("UK registry result count not recognised")}
	n,e:=strconv.Atoi(strings.ReplaceAll(m[1],",",""))
	if e!=nil||n<0||n>limit{return 0,errors.New("UK registry result count exceeds bounded lookup limit")}
	return n,nil
}

func ukSex(value string)string{
	switch strings.ToLower(strings.TrimSpace(value)){case "dog","d","male","m":return "M";case "bitch","b","female","f":return "F"}
	return ""
}

func ukColour(value string)string{
	switch strings.ToUpper(strings.TrimSpace(value)){case "B & W":return "brindle, white markings";case "R & W":return "fawn, white markings";case "B":return "brindle";case "R":return "fawn"}
	return ""
}

func ukProfileID(kind,id string)string{
	if (kind=="dog"||kind=="ped")&&numericID.MatchString(id){return kind+":"+id}
	return ""
}

func northernURL(id string)string{
	kind,value,ok:=strings.Cut(id,":")
	if !ok||ukProfileID(kind,value)==""{return ""}
	return northernOrigin+northernPath+"?"+url.Values{kind:{value}}.Encode()
}

// These links use data-dog IDs rather than navigating via href. The public
// detail UI and Heart List publish the corresponding ?dog= record links.
func northernRef(cell *html.Node,sex string)*Ref{
	if cell==nil{return nil}
	ref:=regionalRef(nodeText(cell),sex)
	if ref==nil{return nil}
	a:=first(cell,func(n *html.Node)bool{return n.Data=="a"&&attr(n,"data-dog")!=""})
	if a!=nil{ref.ID=ukProfileID("dog",attr(a,"data-dog"))}
	return ref
}

func ukRowCells(row *html.Node)[]*html.Node{
	var out []*html.Node
	for c:=row.FirstChild;c!=nil;c=c.NextSibling{
		if c.Type==html.ElementNode&&(c.Data=="td"||c.Data=="th"){out=append(out,c)}
	}
	return out
}

func ukTableColumns(table *html.Node)map[string]int{
	columns:=map[string]int{}
	row:=tag(tag(table,"thead"),"tr")
	for i,c:=range ukRowCellsSafe(row){
		k:=normalize(nodeText(c))
		if _,ok:=columns[k];ok{return nil}
		columns[k]=i
	}
	return columns
}
func ukRowCellsSafe(row *html.Node)[]*html.Node{if row==nil{return nil};return ukRowCells(row)}

type northernPageInfo struct { Count, Page, Pages, Rows int }
var northernPager = regexp.MustCompile(`Page ([0-9]+) of ([0-9]+)`)

func northernRecords(doc *html.Node,offspring bool)([]Record,error){
	rows,info,e:=northernPageRecords(doc,offspring)
	if e!=nil{return nil,e}
	if info.Page!=1||info.Pages!=1||info.Rows!=info.Count{return nil,errors.New("Northern Boxer Club results incomplete or paginated")}
	return rows,nil
}

func northernPageRecords(doc *html.Node,offspring bool)([]Record,northernPageInfo,error){
	info:=northernPageInfo{Page:1,Pages:1}
	bodyID,metaID,pagerID,nameColumn:="d-body","d-meta","d-pager","name"
	if offspring{bodyID,metaID,pagerID,nameColumn="r-body","r-meta","r-pager","dog"}
	body:=elementID(doc,bodyID)
	if body==nil||body.Parent==nil{return nil,info,errors.New("Northern Boxer Club result table missing")}
	count,e:=ukBoundedCount(ukCount,nodeText(elementID(doc,metaID)),1000);if e!=nil{return nil,info,e}
	info.Count=count
	pager:=elementID(doc,pagerID)
	if count>0{
		m:=northernPager.FindStringSubmatch(nodeText(pager))
		if len(m)!=3{return nil,info,errors.New("Northern Boxer Club pagination not recognised")}
		info.Page,_=strconv.Atoi(m[1]);info.Pages,_=strconv.Atoi(m[2])
		if info.Page<1||info.Pages<info.Page||info.Pages>8{return nil,info,errors.New("Northern Boxer Club pagination exceeds bounded lookup limit")}
		next:=first(pager,func(n *html.Node)bool{return n.Data=="button"&&strings.Contains(nodeText(n),"Next")})
		if next==nil||ukDisabled(next)!=(info.Page==info.Pages){return nil,info,errors.New("Northern Boxer Club pagination state inconsistent")}
	}
	cols:=ukTableColumns(body.Parent)
	for _,key:=range []string{nameColumn,"sex","sire","dam"}{if _,ok:=cols[key];!ok{return nil,info,errors.New("Northern Boxer Club columns not recognised")}}
	if !offspring{for _,key:=range []string{"dob","colour"}{if _,ok:=cols[key];!ok{return nil,info,errors.New("Northern Boxer Club dog columns missing")}}}
	var out []Record
	rowCount:=0
	for _,row:=range nodes(body,func(n *html.Node)bool{return n.Data=="tr"}){
		cells:=ukRowCells(row)
		if len(cells)==1&&count==0{continue}
		if len(cells)!=len(cols){return nil,info,errors.New("Northern Boxer Club row layout changed")}
		rowCount++
		ref:=northernRef(cells[cols[nameColumn]],ukSex(nodeText(cells[cols["sex"]])))
		if ref==nil||ref.ID==""{continue}
		r:=Record{Ref:*ref,URL:northernURL(ref.ID),Sire:northernRef(cells[cols["sire"]],"M"),Dam:northernRef(cells[cols["dam"]],"F")}
		if !offspring{
			r.DOB=regionalDate(nodeText(cells[cols["dob"]]))
			r.Colour=ukColour(nodeText(cells[cols["colour"]]))
		}
		if e=validateRecord(r);e!=nil{return nil,info,e}
		out=append(out,r)
	}
	info.Rows=rowCount
	if rowCount>count||count>0&&rowCount==0||info.Pages==1&&rowCount!=count{return nil,info,errors.New("Northern Boxer Club results still loading or incomplete")}
	return out,info,nil
}
func ukDisabled(n *html.Node)bool{
	for _,a:=range n.Attr{if a.Key=="disabled"||a.Key=="aria-disabled"&&a.Val=="true"{return true}}
	return false
}

// A Council record links to the Northern club's dog or pedigree detail.
// It provides name and sex only, not a studbook registration or birth date.
func councilRef(cell *html.Node,sex string)(*Ref,string){
	ref:=regionalRef(nodeText(cell),sex)
	if ref==nil{return nil,""}
	u,e:=url.Parse(attr(tag(cell,"a"),"href"))
	if e!=nil||u.User!=nil||u.Scheme!="https"||(u.Host!="www.thenorthernboxerclub.co.uk"&&u.Host!="thenorthernboxerclub.co.uk")||u.Path!=northernPath{return nil,""}
	if u.Query().Get("dog")!=""&&u.Query().Get("ped")!=""{return nil,""}
	for _,kind:=range []string{"dog","ped"}{
		if id:=ukProfileID(kind,u.Query().Get(kind));id!=""{
			ref.ID=id
			// Store the actual linked detail; do not make a cross-origin
			// request. Remove arbitrary extra parameters.
			link:="https://"+u.Host+northernPath+"?"+url.Values{kind:{u.Query().Get(kind)},"heart":{"1"}}.Encode()
			return ref,link
		}
	}
	return nil,""
}
func councilRecords(doc *html.Node)([]Record,error){
	body:=elementID(doc,"body")
	if body==nil||body.Data!="tbody"||body.Parent==nil{return nil,errors.New("Boxer Breed Council result table missing")}
	count,e:=ukExpectedCount(councilCount,nodeText(elementID(doc,"meta")));if e!=nil{return nil,e}
	cols:=ukTableColumns(body.Parent)
	for _,key:=range []string{"registeredname","sex","score","htdateadded"}{if _,ok:=cols[key];!ok{return nil,errors.New("Boxer Breed Council columns not recognised")}}
	var out []Record
	rowCount:=0
	for _,row:=range nodes(body,func(n *html.Node)bool{return n.Data=="tr"}){
		cells:=ukRowCells(row)
		if len(cells)==1&&attr(row,"id")!=""&&strings.HasPrefix(attr(row,"id"),"L-"){continue}
		if len(cells)==1&&count==0{continue}
		if len(cells)!=len(cols){return nil,errors.New("Boxer Breed Council row layout changed")}
		rowCount++
		ref,link:=councilRef(cells[cols["registeredname"]],ukSex(nodeText(cells[cols["sex"]])))
		if ref==nil{continue}
		r:=Record{Ref:*ref,URL:link}
		if e=validateRecord(r);e!=nil{return nil,e}
		out=append(out,r)
	}
	if count!=rowCount{return nil,errors.New("Boxer Breed Council results incomplete")}
	return out,nil
}

// Match exact profile identifiers when independently published by both UK
// clubs. They share the Northern club's "dog" namespace; ped IDs are a
// separate namespace and are not assumed to be show-dog records.
func sharedUKProfile(a,b Sourced)bool{
	if !((a.Source==northernSource&&b.Source==councilSource)||(a.Source==councilSource&&b.Source==northernSource)){return false}
	return strings.HasPrefix(a.Record.ID,"dog:")&&a.Record.ID==b.Record.ID&&normalize(a.Record.Name)==normalize(b.Record.Name)&&
		compatible(Dog{Sex:a.Record.Sex,DOB:a.Record.DOB},b.Record.Ref)
}
func ukOtherSource(source string)string{
	switch source{case northernSource:return councilSource;case councilSource:return northernSource}
	return ""
}

// Construct a tiny representation of only the rendered result table and
// count/pager. Remove unneeded cells, including breeder, owner and heart
// results, before transporting markup from Chromium to the Go process.
const ukRenderJS = `function(bodyID,metaID,pagerID,keep){
	const body=document.getElementById(bodyID),meta=document.getElementById(metaID),pager=pagerID&&document.getElementById(pagerID);
	if(!body||!meta||body.getClientRects().length===0||meta.getClientRects().length===0||pagerID&&!pager)return "";
	const table=body.closest("table");if(!table)return "";
	const copy=table.cloneNode(true),copyBody=copy.querySelector("tbody");
	if(!copyBody||copyBody.id!==bodyID||copyBody.rows.length>150)return "";
	for(const row of copyBody.rows){for(let i=0;i<row.cells.length;i++){if(row.cells.length>1&&!keep.includes(i))row.cells[i].textContent="";}}
	for(const x of copy.querySelectorAll("script,style,template,img"))x.remove();
	return copy.outerHTML+meta.outerHTML+(pager?pager.outerHTML:"");
}`

func (b *dutchBrowser) ukTab(ctx context.Context,label string)error{
	var done bool
	e:=b.callFunction(ctx,`function(label){const choices=[...document.querySelectorAll("#tabs button")].filter(x=>x.textContent.trim()===label&&x.getClientRects().length>0);if(choices.length!==1)return false;choices[0].click();return true;}`,[]any{label},&done)
	// The actual tab wrapper also exists as a class on some releases.
	if e!=nil{return e}
	if !done{
		e=b.callFunction(ctx,`function(label){const choices=[...document.querySelectorAll("button")].filter(x=>x.textContent.trim()===label&&x.getClientRects().length>0);if(choices.length!==1)return false;choices[0].click();return true;}`,[]any{label},&done)
	}
	if e!=nil{return e};if !done{return errors.New("Northern Boxer Club tab not recognised")};return nil
}

func (b *dutchBrowser) ukSearch(ctx context.Context,query,mode string,pageInfo *northernPageInfo)([]Record,error){
	body,meta,pager,input,submit:="d-body","d-meta","d-pager","d-q","d-go"
	keep:=[]int{0,1,3,4,7,8}
	switch mode{
	case "sire","dam":body,meta,pager,input,submit="r-body","r-meta","r-pager","r-"+mode,"r-go";keep=[]int{4,5,11,12}
	case "council":body,meta,pager,input,submit="body","meta","","q","";keep=[]int{0,2}
	}
	// Search using the visible control. Do not query or expose other filters.
	// Wait for the provider's ordinary result controls to be ready before
	// entering a query, especially on the asynchronously populated Heart List.
	if e:=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.callFunction(ctx,`function(inputID,metaID){const input=document.getElementById(inputID),meta=document.getElementById(metaID);return !!(input&&meta&&input.getClientRects().length&&/\d/.test(meta.textContent));}`,[]any{input,meta},&ready)
		return ready,err
	});e!=nil{return nil,e}
	var before string
	e:=b.callFunction(ctx,`function(value,inputID,buttonID,bodyID,metaID){
		const input=document.getElementById(inputID),button=buttonID&&document.getElementById(buttonID),body=document.getElementById(bodyID),meta=document.getElementById(metaID);
		if(!input||!body||!meta||input.getClientRects().length===0||buttonID&&(!button||button.disabled||button.getClientRects().length===0))return "";
		const snapshot=meta.innerText+"\n"+body.rows.length+"\n"+(body.rows[0]?.cells[0]?.textContent||"");
		input.value=value;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
		if(button)setTimeout(()=>button.click(),0);
		return snapshot;
	}`,[]any{query,input,submit,body,meta},&before)
	if e!=nil{return nil,e}
	if before==""{return nil,errors.New("UK registry search controls unavailable")}
	var records []Record
	var parseErr error
	e=b.wait(ctx,func()(bool,error){
		var snapshot string
		err:=b.callFunction(ctx,`function(bodyID,metaID){const body=document.getElementById(bodyID),meta=document.getElementById(metaID);return body&&meta?meta.innerText+"\n"+body.rows.length+"\n"+(body.rows[0]?.cells[0]?.textContent||""):"";}`,[]any{body,meta},&snapshot)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
		if snapshot==""||snapshot==before{return false,nil}
		var markup string
		if err=b.callFunction(ctx,ukRenderJS,[]any{body,meta,pager,keep},&markup);err!=nil{return false,err}
		if len(markup)==0{return false,nil};if len(markup)>512<<10{return false,errors.New("UK registry results too large")}
		doc,err:=html.Parse(strings.NewReader(markup));if err!=nil{return false,err}
		if mode=="council"{records,parseErr=councilRecords(doc)}else if pageInfo!=nil{
			var info northernPageInfo
			records,info,parseErr=northernPageRecords(doc,true)
			if parseErr==nil&&info.Page!=1{parseErr=errors.New("Northern Boxer Club search not on first page")}
			if parseErr==nil{*pageInfo=info}
		}else{records,parseErr=northernRecords(doc,mode!="dog")}
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,parseErr}
	return records,e
}

func (s *PublicRegistry) ukLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	if len(strings.TrimSpace(d.Name))<2{return nil,nil}
	if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s);if e!=nil{return nil,e};defer b.close()
	mode,path:="dog",northernPath
	if s.Info.ID==councilSource{mode,path="council",councilPath}
	if e=s.browserActionNamed(ctx,"open-search",func(c context.Context)error{return b.navigateRegistryPage(c,path)});e!=nil{return nil,e}
	if mode=="dog"{
		if e=s.browserActionNamed(ctx,"open-dogs",func(c context.Context)error{return b.ukTab(c,"Dogs")});e!=nil{return nil,e}
	}
	var records []Record
	if e=s.browserActionNamed(ctx,"search-name",func(c context.Context)error{var err error;records,err=b.ukSearch(c,regionalName(d.Name),mode,nil);return err});e!=nil{return nil,e}
	found,e:=regionalSelect(s.Info.ID,d,ids,records,true)
	if e!=nil||len(found)!=1||children==nil||mode!="dog"{return found,e}
	parent:=found[0].Record
	role:="sire"
	if parent.Sex=="F"{role="dam"}else if parent.Sex!="M"{return found,errors.New("Northern Boxer Club parent sex unknown")}
	if e=s.browserActionNamed(ctx,"open-results",func(c context.Context)error{return b.ukTab(c,"Results")});e!=nil{return found,e}
	var page northernPageInfo
	if e=s.browserActionNamed(ctx,"search-offspring",func(c context.Context)error{var err error;records,err=b.ukSearch(c,parent.Name,role,&page);return err});e!=nil{return found,e}
	totalRows:=page.Rows
	var warning error
	for page.Page<page.Pages{
		var next []Record
		var info northernPageInfo
		// Each visible Next click is a separately paced browser action.
		e=s.browserActionNamed(ctx,"next-offspring-page",func(c context.Context)error{
			var err error
			next,info,err=b.ukNextOffspringPage(c,page)
			return err
		})
		if e!=nil{warning=e;break}
		totalRows+=info.Rows
		if totalRows>info.Count{warning=errors.New("Northern Boxer Club offspring results overlap or count changed");break}
		records=append(records,next...)
		page=info
	}
	if warning==nil&&totalRows!=page.Count{warning=errors.New("Northern Boxer Club offspring result count incomplete")}
	seen:=map[string]bool{}
	for _,r:=range records{
		p:=r.Sire;if role=="dam"{p=r.Dam}
		// The result filter is name-based; only the exact linked parent
		// identifier verifies a child. Never interpret a show date as DOB.
		if p==nil||p.ID!=parent.ID||r.ID==parent.ID||seen[r.ID]{continue}
		if normalize(p.Name)!=normalize(parent.Name){return found,errors.New("Northern Boxer Club conflicting offspring parent identity")}
		if role=="sire"{r.Sire=&parent.Ref}else{r.Dam=&parent.Ref}
		if e=validateRecord(r);e!=nil{return found,e}
		seen[r.ID]=true
		children[parent.ID]=append(children[parent.ID],Sourced{Source:northernSource,Record:r})
	}
	return found,warning
}


// Follow only the existing visible Next button on a selected parent's results.
// Require the expected page number and stable advertised total before using rows.
func (b *dutchBrowser) ukNextOffspringPage(ctx context.Context, previous northernPageInfo)([]Record,northernPageInfo,error){
	var clicked bool
	err:=b.callFunction(ctx,`function(){const p=document.getElementById("r-pager");if(!p)return false;const buttons=[...p.querySelectorAll("button")].filter(x=>x.textContent.trim().includes("Next")&&!x.disabled&&x.getAttribute("aria-disabled")!=="true"&&x.getClientRects().length>0);if(buttons.length!==1)return false;buttons[0].click();return true;}`,nil,&clicked)
	if err!=nil{return nil,northernPageInfo{},err}
	if !clicked{return nil,northernPageInfo{},errors.New("Northern Boxer Club Next control unavailable")}
	var records []Record
	var info northernPageInfo
	var parseErr error
	err=b.wait(ctx,func()(bool,error){
		var markup string
		e:=b.callFunction(ctx,ukRenderJS,[]any{"r-body","r-meta","r-pager",[]int{4,5,11,12}},&markup)
		if transientCDPContext(e){return false,nil}
		if e!=nil{return false,e}
		if markup==""{return false,nil}
		if len(markup)>512<<10{return false,errors.New("UK registry results too large")}
		doc,e:=html.Parse(strings.NewReader(markup));if e!=nil{return false,e}
		records,info,parseErr=northernPageRecords(doc,true)
		if parseErr!=nil{return false,nil}
		if info.Count!=previous.Count||info.Pages!=previous.Pages{return false,errors.New("Northern Boxer Club pagination total changed")}
		return info.Page==previous.Page+1,nil
	})
	if err!=nil&&parseErr!=nil{return nil,info,parseErr}
	return records,info,err
}
