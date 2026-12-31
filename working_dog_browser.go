package main

// Working-Dog is an ordinary public browser interaction. Values are passed
// as CDP arguments; no hidden API, credentials, cookie replay or bypass of
// the existing fixed-origin and robots policy is used.
import (
	"context"
	"errors"
	"strings"

	"golang.org/x/net/html"
)

// There is no verified public search URL. Discover the visible, explicitly
// labelled dog-search link from the authorised English site's home page.
func (b *dutchBrowser) wdOpenSearch(ctx context.Context)error{
	const fn=`function(){
		const norm=s=>s.trim().toLowerCase().replace(/\s+/g," ").replace(/:$/,"");
		const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
		const labels=e=>[e.getAttribute("aria-label")||"",e.placeholder||"",...[...(e.labels||[])].map(l=>l.textContent)].map(norm);
		const search=["dog name","name of dog","name","hundename","name des hundes","studbook number","registration number","zuchtbuchnummer","dog search","hundesuche","name or studbook number","name, chip number or studbook number"];
		if([...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].some(e=>visible(e)&&labels(e).some(v=>search.includes(v))))return "ready";
		const links=[...document.querySelectorAll("a[href]")].filter(e=>visible(e)&&["dog search","search dogs","hundesuche","hunde suchen"].includes(norm(e.innerText))&&new URL(e.href).origin===location.origin);
		if(links.length!==1)return "";
		setTimeout(()=>links[0].click(),0);return "clicked";
	}`
	before:=b.navigation
	var state string
	if e:=b.callFunction(ctx,fn,nil,&state);e!=nil{return e}
	if state=="ready"{return nil}
	if state!="clicked"{return errors.New("Working-Dog public search link not recognised or requires account")}
	return b.wait(ctx,func()(bool,error){
		var ready bool
		e:=b.evaluate(ctx,`document.readyState==="complete"&&[...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].some(e=>e.getClientRects().length>0)`,&ready)
		if transientCDPContext(e){return false,nil};return ready&&b.navigation>before,e
	})
}

func (b *dutchBrowser) wdSubmit(ctx context.Context,q dutchQuery)([]wdResult,bool,error){
	before:=b.navigation
	const fn=`function(value,registration){
		const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
		const norm=s=>s.trim().toLowerCase().replace(/\s+/g," ").replace(/:$/,"");
		const labels=e=>[e.getAttribute("aria-label")||"",e.placeholder||"",...[...(e.labels||[])].map(l=>l.textContent)].map(norm);
		const names=["dog name","name of dog","name","hundename","name des hundes"];
		const regs=["studbook number","registration number","studbook no.","zuchtbuchnummer","zb-nr.","zuchtbuch-nr."];
		const combined=["name or studbook number","name, chip number or studbook number","name oder zuchtbuchnummer","name, chipnummer oder zuchtbuchnummer","dog search","hundesuche"];
		const fields=[...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].filter(visible);
		let inputs=fields.filter(e=>labels(e).some(v=>(registration?regs:names).includes(v)));
		if(!inputs.length)inputs=fields.filter(e=>labels(e).some(v=>combined.includes(v)));
		if(!inputs.length&&registration)return "missing-registration";
		if(inputs.length!==1)return "unknown";
		const input=inputs[0],root=input.form;
		if(!root||[...root.querySelectorAll("input[type=password],input[type=email]")].some(visible)||new URL(root.action||location.href).origin!==location.origin)return "unknown";
		const buttons=[...root.querySelectorAll("button,input[type=submit]")].filter(e=>visible(e)&&["search","search dogs","find dogs","suchen","hund suchen","hunde suchen"].includes(norm(e.innerText||e.value||"")));
		if(buttons.length!==1)return "unknown";
		const breeds=[...root.querySelectorAll("select")].filter(visible).map(s=>({s,o:[...s.options].filter(o=>["boxer","german boxer","deutscher boxer"].includes(norm(o.textContent)))})).filter(x=>x.o.length===1);
		if(breeds.length>1)return "unknown";
		if(breeds.length===1){const x=breeds[0];x.s.value=x.o[0].value;x.s.dispatchEvent(new Event("input",{bubbles:true}));x.s.dispatchEvent(new Event("change",{bubbles:true}));}
		const snap=()=>[...document.querySelectorAll("table,[role=table],[role=status],[aria-live]")].filter(visible).map(e=>e.innerText).join("\n")+"\n"+document.body.innerText.split("\n").filter(x=>/^(\d+\s+(dogs?|results?|hunde|treffer)|no results|no dogs found|keine hunde gefunden|keine treffer)$/i.test(x.trim())).join("\n");
		window.__boxerWDBefore=snap();window.__boxerWDSnapshot=snap;
		input.value=value;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
		setTimeout(()=>buttons[0].click(),0);return "submitted";
	}`
	var state string
	if e:=b.callFunction(ctx,fn,[]any{q.value,q.registration},&state);e!=nil{return nil,false,e}
	if state=="missing-registration"{return nil,false,nil}
	if state!="submitted"{return nil,false,errors.New("Working-Dog public search form not recognised")}
	var rows []wdResult
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		changed:="false";if b.navigation>before{changed="true"}
		expr:=`(()=>{if(document.readyState!=="complete")return "";const changed=`+changed+`||typeof window.__boxerWDSnapshot==="function"&&window.__boxerWDBefore!==window.__boxerWDSnapshot();if(!changed)return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`
		doc,err:=b.sccRendered(ctx,expr)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
		rows,parseErr=wdRows(doc,false)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,true,parseErr}
	return rows,true,e
}
func (b *dutchBrowser) wdPage(ctx context.Context,id string)([]Record,error){
	base:=wdBaseID(id);if base==""{return nil,errors.New("invalid Working-Dog profile ID")}
	if e:=b.navigateRegistryPage(ctx,wdDetails+base);e!=nil{return nil,e}
	var records []Record
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		doc,err:=b.sccRendered(ctx,`(()=>{if(document.readyState!=="complete")return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
		records,parseErr=wdProfile(doc,base)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,parseErr};return records,e
}

// Only the selected profile's explicitly labelled offspring tab is used.
// Require a public same-document panel identified by the tab; never treat
// siblings, recommended dogs or arbitrary links as offspring.
func (b *dutchBrowser) wdDescendants(ctx context.Context,id string)(*html.Node,error){
	var panel string
	const fn=`function(){
		const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
		const tabs=[...document.querySelectorAll("a,button,[role=tab]")].filter(e=>visible(e)&&["offspring","progeny","descendants","nachkommen","nachzucht"].includes(e.innerText.trim().toLowerCase()));
		if(tabs.length!==1)return "";
		const tab=tabs[0],href=tab.getAttribute("href")||"",target=tab.getAttribute("aria-controls")||tab.getAttribute("data-bs-target")||tab.getAttribute("data-target")||(href.startsWith("#")?href:"");
		const id=target.replace(/^#/,"");
		if(!/^[a-zA-Z0-9_-]+$/.test(id))return "";
		setTimeout(()=>tab.click(),0);return id;
	}`
	if e:=b.callFunction(ctx,fn,nil,&panel);e!=nil{return nil,e}
	if panel==""{return nil,errors.New("Working-Dog offspring tab or public panel not recognised")}
	var doc *html.Node
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		var markup string
		copyFn:=`function(panel,path){
			if(location.pathname!==path||document.readyState!=="complete")return "";
			const p=document.getElementById(panel);if(!p||!p.getClientRects().length||p.hidden||getComputedStyle(p).visibility==="hidden")return "";
			return (`+sccCopyVisibleJS+`)(p);
		}`
		err:=b.callFunction(ctx,copyFn,[]any{panel,wdDetails+wdBaseID(id)},&markup)
		if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
		if markup==""{return false,nil}
		if len(markup)>2<<20{return false,errors.New("Working-Dog offspring panel too large")}
		doc,err=html.Parse(strings.NewReader(markup));if err!=nil{return false,err}
		_,parseErr=wdRows(doc,true)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,parseErr};return doc,e
}
