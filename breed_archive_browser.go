package main

import (
 "context"
 "errors"
 "fmt"

 "golang.org/x/net/html"
)

// Work only with visible public controls; no private AJAX endpoint, login,
// CAPTCHA handling, cookie replay or workaround of the registry policy.
const baSearchControls = `
 const norm=s=>s.trim().toLowerCase().replace(/\s+/g," ").replace(/:$/,"");
 const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
 const labels=e=>[e.getAttribute("aria-label")||"",e.placeholder||"",...[...(e.labels||[])].map(l=>l.textContent)].map(norm);
 const names=["name","dog name","animal name","registered name","name of dog","name of animal"];
 const regs=["registration number","registration no.","registration"];
 const combined=["name or registration number","dog name or registration number","search dogs","search animals","search the archive","dog search","animal search"];
 const fields=()=>[...document.querySelectorAll("input[type=text],input[type=search],input:not([type])")].filter(visible);
`

func (b *dutchBrowser) baOpenSearch(ctx context.Context)error{
 fn:=`function(){`+baSearchControls+`
  if(fields().some(e=>labels(e).some(v=>[...names,...regs,...combined].includes(v))))return "ready";
  const matches=[...document.querySelectorAll("a[href],button")].filter(e=>visible(e)&&["browse the archive","search dogs","dog search","animal search","search animals","search the archive"].includes(norm(e.innerText||e.getAttribute("aria-label")||""))&&(e.tagName!=="A"||new URL(e.href).origin===location.origin));
  if(matches.length!==1)return "waiting";
  setTimeout(()=>matches[0].click(),0);return "clicked";
 }`
 var state string
 e:=b.wait(ctx,func()(bool,error){
  err:=b.callFunction(ctx,fn,nil,&state)
  if transientCDPContext(err){return false,nil}
  return state=="ready"||state=="clicked",err
 })
 if e!=nil{return fmt.Errorf("Breed Archive public search control not recognised: %w",e)}
 if state=="ready"{return nil}
 return b.wait(ctx,func()(bool,error){
  var ready bool
  err:=b.evaluate(ctx,`(()=>{`+baSearchControls+`return document.readyState==="complete"&&fields().some(e=>labels(e).some(v=>[...names,...regs,...combined].includes(v)))})()`,&ready)
  if transientCDPContext(err){return false,nil};return ready,err
 })
}
func (b *dutchBrowser) baSubmit(ctx context.Context,q dutchQuery)([]baLink,bool,error){
 before:=b.navigation
 fn:=`function(value,registration){`+baSearchControls+`
  let inputs=fields().filter(e=>labels(e).some(v=>(registration?regs:names).includes(v)));
  if(!inputs.length)inputs=fields().filter(e=>labels(e).some(v=>combined.includes(v)));
  if(!inputs.length&&registration)return "missing-registration";
  if(inputs.length!==1)return "unknown";
  const input=inputs[0],root=input.form||input.closest("[role=search]");
  if(!root||[...root.querySelectorAll("input[type=password],input[type=email]")].some(visible))return "unknown";
  if(input.form&&new URL(input.form.action||location.href).origin!==location.origin)return "unknown";
  const submit=[...root.querySelectorAll("button,input[type=submit]")].filter(e=>visible(e)&&["search","find","find dogs","search dogs","search animals","find animals"].includes(norm(e.innerText||e.value||e.getAttribute("aria-label")||"")));
  if(submit.length!==1)return "unknown";
  // Snapshot only the public link list and visible result status, excluding
  // the input value (which by itself does not mean search results changed).
  const snapshot=()=>[...document.querySelectorAll("a[href*='/animal/view/'],[role=status],[aria-live]")].filter(visible).map(e=>e.getAttribute("href")||e.innerText).join("\n")+"\n"+document.body.innerText.split("\n").filter(x=>/^(\d+\s+(dogs?|animals?|results?|matches)|no results|no dogs found|no animals found)/i.test(x.trim())).join("\n");
  window.__boxerBABefore=snapshot();window.__boxerBASnapshot=snapshot;
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(input,value);
  input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));
  setTimeout(()=>submit[0].click(),0);return "submitted";
 }`
 var state string
 if e:=b.callFunction(ctx,fn,[]any{q.value,q.registration},&state);e!=nil{return nil,false,e}
 if state=="missing-registration"{return nil,false,nil}
 if state!="submitted"{return nil,false,errors.New("Breed Archive public search form not recognised")}
 var rows []baLink;var parseErr error
 e:=b.wait(ctx,func()(bool,error){
  changed:="false";if b.navigation>before{changed="true"}
  expr:=`(()=>{if(document.readyState!=="complete")return "";const changed=`+changed+`||typeof window.__boxerBASnapshot==="function"&&window.__boxerBABefore!==window.__boxerBASnapshot();if(!changed)return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`
  doc,err:=b.sccRendered(ctx,expr)
  if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
  rows,parseErr=baSearchRows(doc);return parseErr==nil,nil
 })
 if e!=nil&&parseErr!=nil{return nil,true,parseErr};return rows,true,e
}

func (b *dutchBrowser) baPage(ctx context.Context,id string)(Record,*html.Node,error){
 path:=baPath(id)
 if path==""||!b.allowed(b.registry.Origin+path,"Document"){return Record{},nil,errors.New("Breed Archive profile navigation denied")}
 before:=b.navigation
 var nav struct{ErrorText string `json:"errorText"`}
 if e:=b.call(ctx,b.session,"Page.navigate",map[string]string{"url":b.registry.Origin+path},&nav);e!=nil{return Record{},nil,e}
 if nav.ErrorText!=""{return Record{},nil,errors.New("Breed Archive profile navigation failed")}
 var r Record;var doc *html.Node;var parseErr error
 e:=b.wait(ctx,func()(bool,error){
  var info struct{Path string `json:"path"`;Ready bool `json:"ready"`}
  err:=b.evaluate(ctx,`({path:location.pathname,ready:document.readyState==="complete"})`,&info)
  if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
  if !info.Ready||b.navigation<=before{return false,nil}
  actual:=baPathID(info.Path,true)
  if baStableID(actual)!=baStableID(id){return false,errors.New("Breed Archive redirected to a different profile or account page")}
  doc,err=b.sccRendered(ctx,`(`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)`)
  if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
  r,parseErr=baProfile(doc,actual);return parseErr==nil,nil
 })
 if e!=nil&&parseErr!=nil{return r,doc,parseErr};return r,doc,e
}
func (b *dutchBrowser) baOpenOffspring(ctx context.Context,id string)([]baLink,int,error){
 var clicked bool
 const fn=`function(path){
  if(location.pathname!==path)return false;
  const visible=e=>e.getClientRects().length>0&&!e.disabled&&e.getAttribute("aria-disabled")!=="true";
  const controls=[...document.querySelectorAll("a[href],button,[role=tab]")].filter(e=>visible(e)&&e.innerText.trim().toLowerCase()==="matings and offspring");
  if(controls.length!==1)return false;
  const control=controls[0];
  if(control.tagName==="A"&&new URL(control.href).origin!==location.origin)return false;
  setTimeout(()=>control.click(),0);return true;
 }`
 if e:=b.callFunction(ctx,fn,[]any{baPath(id)},&clicked);e!=nil{return nil,0,e}
 if !clicked{return nil,0,errors.New("Breed Archive public matings and offspring control not recognised")}
 var rows []baLink;var count int;var parseErr error
 e:=b.wait(ctx,func()(bool,error){
  var path string
  err:=b.evaluate(ctx,"location.pathname",&path)
  if transientCDPContext(err){return false,nil};if err!=nil{return false,err}
  if baStableID(baPathID(path,true))!=baStableID(id){return false,errors.New("Breed Archive offspring page left selected profile")}
  doc,err:=b.sccRendered(ctx,`(()=>{if(document.readyState!=="complete")return "";return (`+sccCopyVisibleJS+`)(document.querySelector("main")||document.body)})()`)
  if transientCDPContext(err){return false,nil};if err!=nil{return false,err};if doc==nil{return false,nil}
  rows,count,parseErr=baOffspringLinks(doc);return parseErr==nil,nil
 })
 if e!=nil&&parseErr!=nil{return rows,count,parseErr};return rows,count,e
}
