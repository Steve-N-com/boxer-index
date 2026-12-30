package main

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/net/html"
)

var errPORegistrationControl = errors.New("Pedigree Online registration search control not recognised")

func (b *dutchBrowser) poNavigate(ctx context.Context, path string) error {
	if !b.allowed(b.registry.Origin+path,"Document") {
		return errors.New("robots.txt disallows Pedigree Online navigation")
	}
	before:=b.navigation
	var nav struct { ErrorText string `json:"errorText"` }
	if e:=b.call(ctx,b.session,"Page.navigate",map[string]string{"url":b.registry.Origin+path},&nav);e!=nil{return e}
	if nav.ErrorText!="" {return errors.New("Pedigree Online page navigation failed")}
	return b.wait(ctx,func()(bool,error){
		if b.navigation<=before{return false,nil}
		var loc struct { Path string `json:"path"`; Ready bool `json:"ready"` }
		e:=b.evaluate(ctx,`({path:location.pathname,ready:document.readyState==="complete"})`,&loc)
		if transientCDPContext(e){return false,nil}
		if e!=nil{return false,e}
		if !loc.Ready{return false,nil}
		if loc.Path!=path{return false,errors.New("Pedigree Online unexpected navigation destination")}
		return true,nil
	})
}

func (b *dutchBrowser) poPage(ctx context.Context,path string)(*html.Node,error){
	if e:=b.poNavigate(ctx,path);e!=nil{return nil,e}
	return b.poMarkup(ctx)
}
func (b *dutchBrowser) poMarkup(ctx context.Context)(*html.Node,error){
	var markup string
	if e:=b.evaluate(ctx,`document.documentElement.outerHTML`,&markup);e!=nil{return nil,e}
	if len(markup)==0||len(markup)>2<<20{return nil,errors.New("Pedigree Online rendered page missing or too large")}
	return html.Parse(strings.NewReader(markup))
}

// Identify controls by visible accessible labels, never a guessed private
// endpoint. A missing registration control permits a later name search;
// all other unavailable or ambiguous controls fail closed.
func (b *dutchBrowser) poSearch(ctx context.Context,q dutchQuery)(*html.Node,error){
	before:=b.navigation
	var state string
	fn:=`function(value,registration){
	const visible=e=>e.getClientRects().length>0&&!e.disabled;
	const label=e=>[e.getAttribute("aria-label")||"",...[...(e.labels||[])].map(l=>l.textContent)].join(" ").trim().toLowerCase().replace(/:$/,"");
	const opts=registration?["registration number","registry number","registration no."]:["name","dog name","registered name"];
	const inputs=[...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].filter(e=>visible(e)&&opts.includes(label(e)));
	if(inputs.length===0&&registration)return "missing-registration";
	if(inputs.length!==1)return "unknown";
	const input=inputs[0], form=input.form;
	if(!form)return "unknown";
	const submit=[...form.querySelectorAll("button[type=submit],button:not([type]),input[type=submit]")].filter(e=>visible(e)&&/^(search|find dogs?|find)$/i.test((e.textContent||e.value||"").trim()));
	if(submit.length!==1)return "unknown";
	if([...form.querySelectorAll("input[type=password],input[type=email]")].some(visible))return "unknown";
	input.value=value;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
	setTimeout(()=>submit[0].click(),0);return "submitted";
	}`
	if e:=b.callFunction(ctx,fn,[]any{q.value,q.registration},&state);e!=nil{return nil,e}
	if state=="missing-registration"{return nil,errPORegistrationControl}
	if state!="submitted"{return nil,errors.New("Pedigree Online public search form not recognised")}
	// Only a new document is accepted. An unknown AJAX redraw must not be
	// mistaken for stale results from the previous search.
	e:=b.wait(ctx,func()(bool,error){
		if b.navigation<=before{return false,nil}
		var ready bool
		e:=b.evaluate(ctx,`document.readyState==="complete" && (location.pathname==="/directory" || location.pathname==="/search")`,&ready)
		if transientCDPContext(e){return false,nil}
		return ready,e
	})
	if e!=nil{return nil,e}
	return b.poMarkup(ctx)
}
