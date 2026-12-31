package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/net/html"
)

// Browser actions are invoked only inside the registry's shared gate. The
// expressions bind user values as CDP arguments and operate visible controls.

func (b *dutchBrowser) sccMode(ctx context.Context,registration bool)error{
	var result bool
	const fn=`function(registration){
	const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
	const expected=registration?"par son identifiant":"par son nom";
	const tabs=[...document.querySelectorAll("a,button,[role=tab]")].filter(e=>visible(e)&&e.textContent.trim().toLowerCase()===expected);
	if(tabs.length!==1)return false;
	setTimeout(()=>tabs[0].click(),0);return true;
	}`
	e:=b.wait(ctx,func()(bool,error){
		err:=b.callFunction(ctx,fn,[]any{registration},&result)
		if transientCDPContext(err){return false,nil}
		return result,err
	})
	if e!=nil{return fmt.Errorf("LOF Select public search mode not recognised: %w",e)}
	return nil
}

// Capture only visible content. Hidden tab panels and template/script data
// must never be treated as results. A subtree is copied, not executed.
const sccCopyVisibleJS = `function(root){
	if(!root)return "";
	const copy=root.cloneNode(true),a=[root,...root.querySelectorAll("*")],c=[copy,...copy.querySelectorAll("*")];
	for(let i=a.length-1;i>=1;i--){
		const e=a[i],s=getComputedStyle(e);
		if(["SCRIPT","STYLE","TEMPLATE","NOSCRIPT"].includes(e.tagName)||e.hidden||s.display==="none"||s.visibility==="hidden")c[i].remove();
	}
	return copy.outerHTML;
}`

func (b *dutchBrowser) sccRendered(ctx context.Context,expr string)(*html.Node,error){
	var markup string
	if e:=b.evaluate(ctx,expr,&markup);e!=nil{return nil,e}
	if len(markup)==0{return nil,nil}
	if len(markup)>2<<20{return nil,errors.New("LOF Select rendered page too large")}
	return html.Parse(strings.NewReader(markup))
}

// LOF Select's public page has separate name and identifier tabs. The name
// prompt and example placeholder are observed public text. A general
// identifier input is used only when an explicit LOF selector was chosen.
func (b *dutchBrowser) sccSubmit(ctx context.Context,q dutchQuery)([]Ref,error){
	before:=b.navigation
	var state string
	const fn=`function(value,registration){
	const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
	const norm=s=>s.trim().toLowerCase().replace(/\s+/g," ").replace(/:$/,"").trim();
	const label=e=>[e.getAttribute("aria-label")||"",...[...(e.labels||[])].map(l=>l.textContent)].filter(Boolean).map(norm);
	const fields=[...document.querySelectorAll("input[type=text],input[type=search],input[type=number],input:not([type])")].filter(visible);
	const lof=["numéro lof","n° lof","n° de lof","numéro de lof","lof"];
	const names=["nom","nom du chien","nom et/ou affixe","saisissez le nom et/ou l'affixe du chien","saisissez le nom et/ou l’affixe du chien"];
	let inputs=fields.filter(e=>registration?label(e).some(v=>lof.includes(v)):label(e).some(v=>names.includes(v))||norm(e.placeholder||"")==="ex : markus");
	// A generic identifier field is not a LOF field unless a visible
	// identifier-type selector explicitly offers a LOF option.
	if(registration&&inputs.length===0){
		const radios=[...document.querySelectorAll("input[type=radio]")].filter(e=>visible(e)&&label(e).some(v=>lof.includes(v)));
		if(radios.length===1){
			if(!radios[0].checked){radios[0].click();return "configured";}
			inputs=fields.filter(e=>label(e).some(v=>["identifiant","numéro d'identification","numéro d’identification"].includes(v)));
		}
		const options=[...document.querySelectorAll("select")].filter(visible).map(s=>({s,o:[...s.options].filter(o=>lof.includes(norm(o.textContent)))})).filter(x=>x.o.length===1);
		if(inputs.length===0&&options.length===1){
			const x=options[0];
			if(x.s.value!==x.o[0].value){
				x.s.value=x.o[0].value;x.s.dispatchEvent(new Event("input",{bubbles:true}));x.s.dispatchEvent(new Event("change",{bubbles:true}));return "configured";
			}
			inputs=fields.filter(e=>label(e).some(v=>["identifiant","numéro d'identification","numéro d’identification"].includes(v)));
		}
	}
	if(inputs.length!==1)return "waiting";
	const input=inputs[0],root=input.form||input.closest("[role=tabpanel]");
	if(!root||[...root.querySelectorAll("input[type=password],input[type=email]")].some(visible))return "unknown";
	const breeds=[...root.querySelectorAll("select")].filter(visible).map(s=>({s,o:[...s.options].filter(o=>norm(o.textContent)==="boxer")})).filter(x=>x.o.length===1);
	if(breeds.length>1)return "unknown";
	if(breeds.length===1&&breeds[0].s.value!==breeds[0].o[0].value){
		const x=breeds[0];x.s.value=x.o[0].value;x.s.dispatchEvent(new Event("change",{bubbles:true}));return "configured";
	}
	const buttons=[...root.querySelectorAll("button,input[type=submit]")].filter(e=>visible(e)&&/^(rechercher|chercher)$/i.test((e.textContent||e.value||"").trim()));
	if(buttons.length!==1)return "waiting";
	// Observe result changes, not merely a generic DOM mutation. Search
	// results must appear after the search; an already present unchanged
	// table cannot be reused.
	const snapshot=()=>[...document.querySelectorAll("table,[role=table],[role=status],[aria-live]")].filter(visible).map(e=>e.innerText).join("\n")+"\n"+document.body.innerText.split("\n").filter(x=>/aucun résultat|^\d+\s+(résultats?|chiens? trouvés?)$/i.test(x.trim())).join("\n");
	window.__boxerSCCBefore=snapshot();
	window.__boxerSCCSearchSnapshot=snapshot;
	input.value=value;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
	setTimeout(()=>buttons[0].click(),0);return "submitted";
	}`
	// Selecting the visible breed or identifier type can re-render the
	// form. The actual submit remains inside this same bounded user action.
	configured:=0
	e:=b.wait(ctx,func()(bool,error){
		err:=b.callFunction(ctx,fn,[]any{q.value,q.registration},&state)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
		if state=="unknown"{return false,errors.New("LOF Select public search form not recognised")}
		if state=="configured"{configured++;if configured>2{return false,errors.New("LOF Select search controls did not remain selected")}}
		return state=="submitted",nil
	})
	if e!=nil{return nil,e}
	var rows []Ref
	var parseErr error
	e=b.wait(ctx,func()(bool,error){
		changed:="false";if b.navigation>before{changed="true"}
		expr:=`(()=>{if(document.readyState!=="complete"||!location.pathname.startsWith("/lofselect/recherche-chien"))return "";const changed=`+changed+`||typeof window.__boxerSCCSearchSnapshot==="function"&&window.__boxerSCCBefore!==window.__boxerSCCSearchSnapshot();if(!changed)return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`
		doc,err:=b.sccRendered(ctx,expr)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
		rows,parseErr=sccRows(doc,false)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,parseErr}
	return rows,e
}

func (b *dutchBrowser) sccPage(ctx context.Context,id string)(Record,error){
	if e:=b.navigateRegistryPage(ctx,sccDogPath+id);e!=nil{return Record{},e}
	var r Record
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		doc,err:=b.sccRendered(ctx,`(()=>{if(document.readyState!=="complete")return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
		r,parseErr=sccProfile(doc,id)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return Record{},parseErr}
	return r,e
}

// The descendants tab must point to an identifiable panel via its own
// accessibility/fragment relationship. Unrelated or hidden links on the
// profile page are never interpreted as descendants.
func (b *dutchBrowser) sccDescendants(ctx context.Context,id string)(string,*html.Node,error){
	var panel string
	const fn=`function(){
	const visible=e=>e.getClientRects().length>0&&!e.disabled;
	const tabs=[...document.querySelectorAll("a,button,[role=tab]")].filter(e=>visible(e)&&/^descendance(?:\s*\(\d+\))?$/i.test(e.textContent.trim()));
	if(tabs.length!==1)return "";
	const tab=tabs[0],href=tab.getAttribute("href")||"",target=tab.getAttribute("aria-controls")||tab.getAttribute("data-bs-target")||tab.getAttribute("data-target")||(href.startsWith("#")?href:"");
	const id=target.replace(/^#/,"");
	if(!/^[a-zA-Z0-9_-]+$/.test(id))return "";
	setTimeout(()=>tab.click(),0);return id;
	}`
	e:=b.wait(ctx,func()(bool,error){
		err:=b.callFunction(ctx,fn,nil,&panel)
		if transientCDPContext(err){return false,nil}
		return panel!="",err
	})
	if e!=nil{return "",nil,fmt.Errorf("LOF Select descendants tab or panel not recognised: %w",e)}
	doc,e:=b.sccReadDescendants(ctx,id,panel,"")
	return panel,doc,e
}

// The signature tracks the actual candidate set rather than spinners or
// pagination labels. A repeated page is never passed off as new results.
func sccDescendantSignature(doc *html.Node,id string)string{
	rows,err:=sccRowsPage(doc,true,true)
	if err==nil{
		var keys []string
		for _,r:=range rows{keys=append(keys,r.ID)}
		return strings.Join(keys,"|")
	}
	return strings.Join(sccDescendantCandidates(doc,id),"|")
}
func (b *dutchBrowser) sccReadDescendants(ctx context.Context,id,panel,previous string)(*html.Node,error){
	var doc *html.Node
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		var markup string
		fn:=`function(panel,path){
			if(location.pathname!==path||document.readyState!=="complete")return "";
			const p=document.getElementById(panel);if(!p||!p.getClientRects().length||p.hidden||getComputedStyle(p).visibility==="hidden"||p.getAttribute("aria-busy")==="true")return "";
			return (`+sccCopyVisibleJS+`)(p);
		}`
		err:=b.callFunction(ctx,fn,[]any{panel,sccDogPath+id},&markup)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
		if markup==""{return false,nil}
		if len(markup)>2<<20{return false,errors.New("LOF Select descendants panel too large")}
		doc,err=html.Parse(strings.NewReader(markup));if err!=nil{return false,err}
		_,parseErr=sccRowsPage(doc,true,true)
		if parseErr!=nil&&len(sccDescendantCandidates(doc,id))==0{return false,nil}
		return previous==""||sccDescendantSignature(doc,id)!=previous,nil
	})
	if e!=nil&&parseErr!=nil{return nil,errors.Join(e,parseErr)}
	return doc,e
}

func (b *dutchBrowser) sccNextDescendants(ctx context.Context,id,panel,previous string)(*html.Node,error){
	const fn=`function(panel,path){
		if(location.pathname!==path)return false;
		const p=document.getElementById(panel);if(!p)return false;
		const enabled=e=>e.getClientRects().length>0&&!e.disabled&&!e.closest('[aria-disabled="true"],.disabled,[hidden]');
		const links=[...p.querySelectorAll("a,button")].filter(e=>enabled(e)&&(e.getAttribute("rel")==="next"||/^(page suivante|suivant)$/i.test(e.getAttribute("aria-label")||"")||/^(suivant|suivante|voir plus|charger plus)$/i.test(e.textContent.trim())));
		if(links.length!==1)return false;
		setTimeout(()=>links[0].click(),0);return true;
	}`
	var clicked bool
	if e:=b.callFunction(ctx,fn,[]any{panel,sccDogPath+id},&clicked);e!=nil{return nil,e}
	if !clicked{return nil,errors.New("LOF Select next descendant page control not recognised")}
	return b.sccReadDescendants(ctx,id,panel,previous)
}

// Each pagination click and fallback profile visit receives its own shared
// request gate. Keep verified offspring even if a later page fails.
func (s *PublicRegistry) sccCollectOffspring(ctx context.Context,b *dutchBrowser,parent Record)([]Sourced,error){
	var panel string
	var doc *html.Node
	if e:=s.browserActionNamed(ctx,"open-offspring",func(c context.Context)error{
		var err error;panel,doc,err=b.sccDescendants(c,parent.ID);return err
	});e!=nil{return nil,e}
	var result []Sourced
	var warning error
	seen,seenPages,candidates:=map[string]bool{},map[string]bool{},map[string]bool{}
	total:=-1
	tableOnly:=true
	for page:=0;page<100;page++{
		sig:=sccDescendantSignature(doc,parent.ID)
		if seenPages[sig]{warning=errors.Join(warning,errors.New("LOF Select repeated descendant page"));break}
		seenPages[sig]=true
		rows,err:=sccRowsPage(doc,true,true)
		count,countErr:=sccResultCount(doc,true)
		if countErr==nil{
			if total>=0&&count!=total{warning=errors.Join(warning,errors.New("LOF Select descendant counts changed between pages"))}
			total=max(total,count)
		}
		if err==nil&&(parent.Sex=="M"||parent.Sex=="F"||len(rows)==0){
			items,err:=sccOffspringRows(rows,parent)
			if err!=nil{warning=errors.Join(warning,err);break}
			for _,item:=range items{
				if !seen[item.Record.ID]{seen[item.Record.ID]=true;result=append(result,item)}
			}
		}else{
			tableOnly=false
			for _,id:=range sccDescendantCandidates(doc,parent.ID){candidates[id]=true}
		}
		if sccNextControl(doc)==nil{break}
		if page==99{warning=errors.Join(warning,errors.New("LOF Select descendant page limit reached"));break}
		e:=s.browserActionNamed(ctx,"next-offspring-page",func(c context.Context)error{
			var err error;doc,err=b.sccNextDescendants(c,parent.ID,panel,sig);return err
		})
		if e!=nil{warning=errors.Join(warning,e);break}
	}
	// In grouped litter/card displays, other-parent links may occur alongside
	// puppies. Verify the direct sire/dam field on each candidate before import.
	for _,id:=range sortedSCCIDs(candidates){
		if seen[id]{continue}
		var child Record
		e:=s.browserActionNamed(ctx,"verify-offspring-profile",func(c context.Context)error{
			var err error;child,err=b.sccPage(c,id);return err
		})
		if e!=nil{warning=errors.Join(warning,e);break}
		if item,ok:=sccVerifiedChild(child,parent);ok{
			seen[id]=true;result=append(result,item)
		}
	}
	if total<0||len(result)!=total{
		warning=errors.Join(warning,fmt.Errorf("LOF Select incomplete offspring list: %d verified, advertised total %d",len(result),total))
	}
	if !tableOnly{logger(ctx).Info("LOF Select verified offspring from alternative layout","candidates",len(candidates),"verified",len(result))}
	return result,warning
}

func sortedSCCIDs(ids map[string]bool)[]string{
	out:=make([]string,0,len(ids))
	for id:=range ids{out=append(out,id)}
	sort.Strings(out)
	return out
}
