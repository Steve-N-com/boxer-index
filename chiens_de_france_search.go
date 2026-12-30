package main

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var cdfCount = regexp.MustCompile(`(?i)^([0-9]+) (?:résultats?|chiens? trouvés?)$`)

// The central public directory lists links such as "Boxer <dog name>".
// Require a result heading and a complete explicit count before accepting
// a match. Suggestions on the unsubmitted directory are never candidates.
func cdfSearchCandidates(doc *html.Node, dog Dog)(map[string]bool,error){
	tokens:=cdfTokens(doc)
	active:=false
	count:=-1
	seen:=map[string]bool{}
	found:=map[string]bool{}
	for _,t:=range tokens{
		if t.heading{
			if strings.HasPrefix(cdfLabel(t.text),"résultats de recherche")||cdfLabel(t.text)=="résultats"{
				active=true
				continue
			}
			if !active {continue}
			// Cards may contain headings; only explicit recommendation sections
			// terminate the result list.
			if strings.HasPrefix(cdfLabel(t.text),"les autres")||strings.Contains(cdfLabel(t.text),"à vendre"){active=false}
		}
		if !active{continue}
		if m:=cdfCount.FindStringSubmatch(t.text);len(m)==2{
			n,e:=strconv.Atoi(m[1]);if e!=nil||n>1000{return nil,errors.New("Chiens de France search result limit exceeded")}
			if count>=0&&count!=n{return nil,errors.New("Chiens de France conflicting search counts")}
			count=n
		}
		if t.link==""{continue}
		seen[t.link]=true
		name:=strings.TrimSpace(t.text)
		if strings.HasPrefix(strings.ToLower(name),"boxer ") && normalize(cdfName(name[len("Boxer "):]))==normalize(cdfName(dog.Name)){
			found[t.link]=true
		}
	}
	if count<0 || len(seen)!=count{return nil,errors.New("Chiens de France search result layout or pagination not recognised; provide profile URL")}
	if first(doc,func(n *html.Node)bool{return n.Data=="a"&&(attr(n,"rel")=="next"||strings.EqualFold(attr(n,"aria-label"),"Page suivante"))})!=nil{return nil,errors.New("Chiens de France paginated search; provide profile URL")}
	if len(found)>2 || len(found)>1&&len(dog.Registrations)==0&&dog.DOB==""{return nil,errors.New("Chiens de France ambiguous name; provide registration, date or URL")}
	return found,nil
}

func (s *PublicRegistry) cdfSearch(ctx context.Context,d Dog)(map[string]bool,error){
	name:=strings.TrimSpace(cdfName(d.Name))
	if len(name)<2||len(name)>300{return nil,nil}
	if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s)
	if e!=nil{return nil,e}
	defer b.close()
	if e=s.browserActionNamed(ctx,"open-search",func(c context.Context)error{return b.navigateRegistryPage(c,cdfDirectory)});e!=nil{return nil,e}
	var doc *html.Node
	e=s.browserActionNamed(ctx,"search-name",func(c context.Context)error{
		var err error
		doc,err=b.cdfSubmit(c,name,d)
		return err
	})
	if e!=nil{return nil,e}
	return cdfSearchCandidates(doc,d)
}

// Use only an explicitly named dog-name control in the actual public form.
// No guessed API, registration endpoint or wildcard breed crawl.
func (b *dutchBrowser) cdfSubmit(ctx context.Context,name string,d Dog)(*html.Node,error){
	before:=b.navigation
	var ok bool
	fn:=`function(value){
	const visible=e=>e.getClientRects().length>0&&!e.disabled;
	const label=e=>[e.getAttribute("aria-label")||"",...[...(e.labels||[])].map(l=>l.textContent)].join(" ").trim().toLowerCase().replace(/:$/,"");
	const valid=["nom du chien","nom","nom de chien"];
	const inputs=[...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].filter(e=>visible(e)&&valid.includes(label(e)));
	if(inputs.length!==1||!inputs[0].form)return false;
	const input=inputs[0], form=input.form;
	const buttons=[...form.querySelectorAll("button[type=submit],button:not([type]),input[type=submit]")].filter(e=>visible(e)&&/^(chercher|rechercher)$/i.test((e.textContent||e.value||"").trim()));
	if(buttons.length!==1||[...form.querySelectorAll("input[type=password],input[type=email]")].some(visible))return false;
	input.value=value;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
	setTimeout(()=>buttons[0].click(),0);return true;
	}`
	if e:=b.callFunction(ctx,fn,[]any{name},&ok);e!=nil{return nil,e}
	if !ok{return nil,errors.New("Chiens de France public name search control not recognised; provide profile URL")}
	var doc *html.Node
	var parseErr error
	e:=b.wait(ctx,func()(bool,error){
		// Read the new result markup in the same evaluation as the ready
		// check. A frame event can arrive while a command is evaluating
		// the old search form, so do not accept it on navigation alone.
		var markup string
		err:=b.evaluate(ctx,`document.readyState==="complete" && location.pathname.startsWith("/chiens") ? document.documentElement.outerHTML : ""`,&markup)
		if transientCDPContext(err){return false,nil}
		if err!=nil{return false,err}
		if b.navigation<=before||markup==""{return false,nil}
		if len(markup)>2<<20{return false,errors.New("Chiens de France results too large")}
		doc,err=html.Parse(strings.NewReader(markup))
		if err!=nil{return false,err}
		_,parseErr=cdfSearchCandidates(doc,d)
		return parseErr==nil,nil
	})
	if e!=nil&&parseErr!=nil{return nil,parseErr}
	if e!=nil{return nil,e}
	return doc,nil
}
