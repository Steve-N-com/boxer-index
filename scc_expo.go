package main

// SCC Expo renders its public event catalogues client-side. Use the existing
// Chromium relay, with one paced action per navigation. No private API, login,
// result PDF or unrelated dog profile is accessed.
import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var sccExpoHeading = regexp.MustCompile(`^([0-9]+)\s+[-–]?\s*(.+?)(?:\s+\(C\))?$`)

type expoRendered struct {
	Headings []string `json:"headings"`
	Text string `json:"text"`
	Links []struct {
		URL string `json:"url"`
		Text string `json:"text"`
	} `json:"links"`
}

func sccExpoProfile(page expoRendered, location string)(Record,error){
	r:=Record{URL:location}
	var number string
	for _,heading:=range page.Headings {
		m:=sccExpoHeading.FindStringSubmatch(strings.TrimSpace(heading))
		if len(m)!=3 || strings.Contains(m[2],"{{") {continue}
		if number!="" {return r,errors.New("ambiguous SCC Expo dog heading")}
		number,r.Name=m[1],strings.TrimSpace(m[2])
	}
	fields:=map[string]string{}
	labels:=[]string{"numéro d'enregistrement","sexe","race","date de naissance","père","mère","puce","tatouage","eleveur","éleveur","propriétaire","date de jugement","résultats","commentaire de jugement"}
	labelValue:=func(line string)(string,string){
		line=strings.TrimSpace(line)
		lower:=strings.ToLower(line)
		for _,label:=range labels{
			if lower==label || lower==label+":" {return label,""}
			if strings.HasPrefix(lower,label+":"){return label,strings.TrimSpace(line[len(label)+1:])}
		}
		return "",""
	}
	lines:=strings.Split(page.Text,"\n")
	for i,line:=range lines {
		label,value:=labelValue(line)
		switch label {
		case "numéro d'enregistrement","sexe","race","date de naissance","père","mère":
			if _,exists:=fields[label];exists{return r,errors.New("ambiguous SCC Expo identity label")}
			if value=="" {
				j:=i+1
				for j<len(lines)&&strings.TrimSpace(lines[j])==""{j++}
				if j<len(lines) {
					if next,_:=labelValue(lines[j]);next=="" {value=strings.TrimSpace(lines[j])}
				}
			}
			fields[label]=value
		}
	}
	r.Sex=sccSex(fields["sexe"])
	r.DOB=expoDate(fields["date de naissance"])
	breed:=fields["race"]
	if !strings.HasPrefix(strings.ToLower(breed),"boxer") || r.Sex=="" || r.DOB=="" || number=="" {
		return r,errors.New("SCC Expo rendered Boxer profile not recognised")
	}
	r.Colour=expoColour(breed)
	expoRegistration(&r.Ref,fields["numéro d'enregistrement"])
	r.Sire,r.Dam=expoParent(fields["père"],"M"),expoParent(fields["mère"],"F")
	r.ID=expoID(r,location,number)
	return r,validateRecord(r)
}

func (b *dutchBrowser) sccExpoPage(ctx context.Context,u *url.URL)(expoRendered,error){
	var page expoRendered
	if !b.allowed(u.String(),"Document"){return page,errors.New("robots.txt disallows SCC Expo catalogue")}
	before:=b.navigation
	var nav struct{ErrorText string `json:"errorText"`}
	if e:=b.call(ctx,b.session,"Page.navigate",map[string]string{"url":u.String()},&nav);e!=nil{return page,e}
	if nav.ErrorText!=""{return page,errors.New("SCC Expo navigation failed")}
	profile:=strings.HasSuffix(strings.ToLower(u.Path),"subject")
	e:=b.wait(ctx,func()(bool,error){
		var actual string
		if e:=b.evaluate(ctx,`document.readyState==="complete" ? location.href : ""`,&actual);e!=nil{
			if transientCDPContext(e){return false,nil};return false,e
		}
		if actual=="" || b.navigation<=before{return false,nil}
		got,e:=exhibitionURL(sccExpoSource,actual)
		if e!=nil || got.String()!=u.String(){return false,errors.New("unexpected SCC Expo navigation destination")}
		e=b.evaluate(ctx,`(()=>{const visible=e=>e.getClientRects().length>0;
			const links=[...document.querySelectorAll("a[href]")].filter(e=>visible(e)&&/\/Home\/EcatalogSubject/i.test(e.href)).slice(0,1001).map(e=>({url:e.href,text:(e.closest("tr,li")||e).innerText.slice(0,1000)}));
			return {headings:[...document.querySelectorAll("h3,h4,h5")].filter(visible).map(e=>e.innerText),text:document.body.innerText.slice(0,1000000),links};})()`,&page)
		if e!=nil{return false,e}
		if profile {
			_,e=sccExpoProfile(page,u.String())
			return e==nil,nil
		}
		// Indexed catalogue shows a loading template before Angular has
		// finished. Only real public profile links establish a usable page.
		return len(page.Links)>0 && !strings.Contains(page.Text,"Chargement des données"),nil
	})
	return page,e
}

func (s *PublicRegistry) sccExpoRecords(ctx context.Context,u *url.URL,d Dog)([]Record,error){
	if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s);if e!=nil{return nil,e};defer b.close()
	var page expoRendered
	if e=s.browserActionNamed(ctx,"open-exhibition-catalogue",func(c context.Context)error{var err error;page,err=b.sccExpoPage(c,u);return err});e!=nil{return nil,e}
	if strings.HasSuffix(strings.ToLower(u.Path),"subject"){
		r,e:=sccExpoProfile(page,u.String());if e!=nil{return nil,e};return []Record{r},nil
	}
	if len(page.Links)>1000{return nil,errors.New("SCC Expo catalogue link limit exceeded")}
	// Follow only links whose visible row mentions the requested name or
	// registration. A row may list a parent, in which case the profile's
	// explicit parent field determines whether the relationship is relevant.
	var candidates []*url.URL
	seen:=map[string]bool{}
	for _,link:=range page.Links{
		key:=normalize(link.Text)
		match:=normalize(d.Name)!="" && strings.Contains(key,normalize(d.Name))
		for _,reg:=range d.Registrations{if reg.Registration!=""&&strings.Contains(key,normalize(reg.Registry+reg.Registration)){match=true}}
		if !match{continue}
		target,err:=exhibitionURL(sccExpoSource,link.URL)
		if err!=nil || !strings.HasSuffix(strings.ToLower(target.Path),"subject") || target.Query().Get("idMani")!=u.Query().Get("idMani") || target.Query().Get("day")!=u.Query().Get("day"){continue}
		if !seen[target.String()]{seen[target.String()]=true;candidates=append(candidates,target)}
	}
	if len(candidates)>4{return nil,errors.New("SCC Expo matching catalogue links exceed lookup limit; choose a dog profile URL")}
	var records []Record
	for _,target:=range candidates{
		if e=s.browserActionNamed(ctx,"open-exhibition-dog",func(c context.Context)error{var err error;page,err=b.sccExpoPage(c,target);return err});e!=nil{return records,e}
		r,e:=sccExpoProfile(page,target.String());if e!=nil{return records,e}
		records=append(records,r)
	}
	return records,nil
}
