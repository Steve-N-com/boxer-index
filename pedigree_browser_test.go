package main

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Exercise the actual embedded UI under its production content security
// policy, using the existing isolated Chromium service and local fixtures.
func TestPedigreeGraphBrowserRenderedUI(t *testing.T) {
	if os.Getenv("TEST_CHROMIUM")!="1" {
		t.Skip("set TEST_CHROMIUM=1 with working Chromium or an isolated browser service")
	}
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
	defer cancel()
	files,e:=fs.Sub(assets,"web")
	if e!=nil{t.Fatal(e)}
	static:=http.FileServer(http.FS(files))
	root:=graphNode{Dog:Dog{ID:1,Name:"Example Boxer"}}
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("Content-Security-Policy","default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w,"User-agent: *")
		case "/api/status":
			writeJSON(w,200,map[string]int{"conflicts":0})
		case "/api/dogs":
			writeJSON(w,200,map[string]any{"items":[]Dog{},"total":0,"page":1,"total_pages":1})
		case "/api/dogs/2/pedigree":
			g:=pedigreeGraph{RootID:2,Nodes:[]graphNode{{Dog:Dog{ID:2,Name:"Shared sire"}}},Edges:[]graphEdge{}}
			if r.URL.Query().Get("up")!="0"{
				g.Nodes=append(g.Nodes,graphNode{Dog:Dog{ID:5,Name:"Grandparent"},AncestorDepth:1})
				g.Edges=append(g.Edges,graphEdge{5,2,"dam"})
			}
			if r.URL.Query().Get("down")!="0"{
				g.Nodes=append(g.Nodes,graphNode{Dog:root.Dog,OffspringDepth:1})
				g.Edges=append(g.Edges,graphEdge{2,1,"sire"})
			}
			writeJSON(w,200,g)
		case "/api/dogs/1/pedigree":
			g:=pedigreeGraph{RootID:1,Nodes:[]graphNode{root},Edges:[]graphEdge{}}
			if r.URL.Query().Get("up")!="0" {
				g.Nodes=append(g.Nodes,graphNode{Dog:Dog{ID:2,Name:"Shared sire"},AncestorDepth:1},graphNode{Dog:Dog{ID:3,Name:"Dam"},AncestorDepth:1},graphNode{Dog:Dog{ID:5,Name:"Grandparent"},AncestorDepth:2})
				g.Edges=append(g.Edges,graphEdge{2,1,"sire"},graphEdge{3,1,"dam"},graphEdge{2,3,"sire"},graphEdge{5,2,"dam"})
			}
			if r.URL.Query().Get("down")!="0" {
				g.Nodes=append(g.Nodes,graphNode{Dog:Dog{ID:4,Name:"Offspring"},OffspringDepth:1})
				g.Edges=append(g.Edges,graphEdge{1,4,"sire"})
			}
			writeJSON(w,200,g)
		default:
			static.ServeHTTP(w,r)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	if e=s.ensureRobots(ctx);e!=nil{t.Fatal(e)}
	b,e:=newDutchBrowser(ctx,s)
	if e!=nil{t.Fatal(e)}
	defer b.close()
	if e=b.call(ctx,b.session,"Emulation.setDeviceMetricsOverride",map[string]any{"width":1280,"height":900,"deviceScaleFactor":1,"mobile":false},nil);e!=nil{t.Fatal(e)}
	// Inspect actual canvas strokes, not merely the graph's computed
	// rank metadata. The test hook runs before the app scripts.
	if e=b.call(ctx,b.session,"Page.addScriptToEvaluateOnNewDocument",map[string]string{"source":`(()=>{
		window.__pedigreeStrokes=[];
		const stroke=CanvasRenderingContext2D.prototype.stroke;
		CanvasRenderingContext2D.prototype.stroke=function(...args){
			if(this.canvas.classList.contains('pedigree-edges')&&window.__pedigreeStrokes.length<128)
				window.__pedigreeStrokes.push({color:this.strokeStyle,dash:this.getLineDash(),alpha:this.globalAlpha,width:this.lineWidth});
			return stroke.apply(this,args);
		};
	})()`},nil);e!=nil{t.Fatal(e)}
	if e=b.call(ctx,b.session,"Page.navigate",map[string]string{"url":server.URL+"/#pedigree/1?up=2&down=1"},nil);e!=nil{t.Fatal(e)}
	// Confirm that all five real cards appear, the shared sire is only once,
	// layout coordinates apply despite CSP, and the canvas paints connections.
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`(()=>{const cards=[...document.querySelectorAll('.pedigree-node')],canvas=document.querySelector('.pedigree-edges');if(cards.length!==5||!canvas||!canvas.width||!canvas.height)return false;const sire=cards.filter(x=>x.querySelector('.pedigree-name')?.textContent==='Shared sire');const root=document.querySelector('.pedigree-node.selected');return sire.length===1&&parseFloat(sire[0].style.top)<parseFloat(root.style.top)&&canvas.getContext('2d').getImageData(0,0,canvas.width,canvas.height).data.some((n,i)=>i%4===3&&n>0)})()`,&ready)
		if transientCDPContext(err){return false,nil}
		return ready,err
	})
	if e!=nil{t.Fatalf("pedigree graph did not render: %v",e)}
	var lineStyles bool
	e=b.evaluate(ctx,`(()=>{const strokes=window.__pedigreeStrokes||[];return strokes.some(x=>x.color==='#47799c'&&x.dash.length===2)&&strokes.some(x=>x.color==='#47799c'&&!x.dash.length)&&strokes.some(x=>x.color==='#a85632'&&!x.dash.length)&&getComputedStyle(document.querySelector('.pedigree-legend i.dam')).borderTopStyle==='solid'&&getComputedStyle(document.querySelector('.pedigree-legend i.multi-generation')).borderTopStyle==='dashed'})()`,&lineStyles)
	if e!=nil||!lineStyles{t.Fatalf("pedigree canvas line styles did not distinguish generation gaps: %v",e)}


	// Exercise the real hover and focus handlers, checking both the
	// visible cards and the highlighted (fully opaque) canvas connections.
	checkHover:=func(action string, names string, edges int){
		t.Helper()
		var changed bool
		err:=b.evaluate(ctx,`(()=>{const cards=[...document.querySelectorAll('.pedigree-node')],card=cards.find(x=>x.querySelector('.pedigree-name').textContent==='Grandparent');window.__pedigreeStrokes=[];`+action+`;return true})()`,&changed)
		if err!=nil||!changed{t.Fatalf("hover action failed: %v",err)}
		err=b.wait(ctx,func()(bool,error){
			var ready bool
			err:=b.evaluate(ctx,fmt.Sprintf(`(()=>{const names=[...document.querySelectorAll('.pedigree-node:not(.pedigree-dimmed) .pedigree-name')].map(x=>x.textContent).sort().join('|');const strokes=window.__pedigreeStrokes;return names===%q&&strokes.length>=5&&strokes.slice(-5).filter(x=>x.alpha===1).length===%d})()`,names,edges),&ready)
			if transientCDPContext(err){return false,nil};return ready,err
		})
		if err!=nil{t.Fatalf("unexpected hover highlights (%s): %v",names,err)}
	}
	var noToggle bool
	e=b.evaluate(ctx,`!document.querySelector('#pedigree-highlight-path')&&!document.querySelector('.pedigree-controls').textContent.includes('Highlight all paths to selected dog')`,&noToggle)
	if e!=nil||!noToggle{t.Fatalf("path checkbox should not be rendered: %v",e)}
	checkHover(`card.dispatchEvent(new PointerEvent('pointerenter'))`,"Dam|Example Boxer|Grandparent|Shared sire",4)
	// The shared sire has both a direct edge to the selected dog and a
	// longer directed lineage through the dam. Both must be highlighted,
	// but hovering the dam must not reverse direction through her sire.
	checkHover(`document.querySelectorAll('.pedigree-node').forEach(x=>{if(x.querySelector('.pedigree-name').textContent==='Shared sire')x.dispatchEvent(new PointerEvent('pointerenter'))})`,"Dam|Example Boxer|Shared sire",3)
	checkHover(`document.querySelectorAll('.pedigree-node').forEach(x=>{if(x.querySelector('.pedigree-name').textContent==='Dam')x.dispatchEvent(new PointerEvent('pointerenter'))})`,"Dam|Example Boxer",1)
	checkHover(`card.dispatchEvent(new PointerEvent('pointerenter'))`,"Dam|Example Boxer|Grandparent|Shared sire",4)
	checkHover(`card.dispatchEvent(new PointerEvent('pointerleave'))`,"Dam|Example Boxer|Grandparent|Offspring|Shared sire",5)
	checkHover(`card.querySelector('.pedigree-name').focus()`,"Dam|Example Boxer|Grandparent|Shared sire",4)
	checkHover(`card.querySelector('.pedigree-name').blur()`,"Dam|Example Boxer|Grandparent|Offspring|Shared sire",5)
	// A descendant highlights only the lineage to the selected dog.
	checkHover(`document.querySelectorAll('.pedigree-node').forEach(x=>{if(x.querySelector('.pedigree-name').textContent==='Offspring')x.dispatchEvent(new PointerEvent('pointerenter'))})`,"Example Boxer|Offspring",1)
	checkHover(`card.dispatchEvent(new PointerEvent('pointerenter'));card.dispatchEvent(new PointerEvent('pointerleave'))`,"Dam|Example Boxer|Grandparent|Offspring|Shared sire",5)

	var clicked bool
	e=b.evaluate(ctx,`(()=>{const button=document.querySelector('.pedigree-fullscreen-button'),viewport=document.querySelector('.pedigree-viewport');window.__normalGraph={width:viewport.clientWidth,height:viewport.clientHeight,zoom:document.querySelector('.pedigree-controls .actions .help').textContent};button.click();return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("fullscreen button click failed: %v",e)}
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`(()=>{const container=document.querySelector('#pedigree-graph-result'),viewport=document.querySelector('.pedigree-viewport'),canvas=document.querySelector('.pedigree-edges'),button=document.querySelector('.pedigree-fullscreen-button'),frame=document.querySelector('.pedigree-frame').getBoundingClientRect(),r=container.getBoundingClientRect(),b=button.getBoundingClientRect(),normal=window.__normalGraph;return container.classList.contains('pedigree-fullscreen')&&r.left===0&&r.top===0&&Math.abs(r.width-innerWidth)<2&&Math.abs(r.height-innerHeight)<2&&viewport.clientWidth>normal.width&&viewport.clientHeight>normal.height&&canvas.width===viewport.clientWidth&&canvas.height===viewport.clientHeight&&button.getAttribute('aria-pressed')==='true'&&button.getAttribute('aria-label')==='Exit full screen'&&b.right<=frame.right&&b.bottom<=frame.bottom&&frame.right-b.right<64&&frame.bottom-b.bottom<64&&document.body.classList.contains('pedigree-fullscreen-active')&&document.querySelector('.sidebar').inert&&document.querySelector('.pedigree-controls .actions .help').textContent===normal.zoom&&document.querySelectorAll('.pedigree-node').length===5&&!document.querySelector('#pedigree-highlight-path')})()`,&ready)
		if transientCDPContext(err){return false,nil};return ready,err
	})
	if e!=nil{t.Fatalf("pedigree did not fill browser window: %v",e)}
	checkHover(`card.dispatchEvent(new PointerEvent('pointerenter'))`,"Dam|Example Boxer|Grandparent|Shared sire",4)
	checkHover(`card.dispatchEvent(new PointerEvent('pointerleave'))`,"Dam|Example Boxer|Grandparent|Offspring|Shared sire",5)
	e=b.evaluate(ctx,`(()=>{document.querySelector('.pedigree-fullscreen-button').click();return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("exit fullscreen click failed: %v",e)}
	normalView:=func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`(()=>{const c=document.querySelector('#pedigree-graph-result'),v=document.querySelector('.pedigree-viewport'),canvas=document.querySelector('.pedigree-edges'),b=document.querySelector('.pedigree-fullscreen-button'),normal=window.__normalGraph;return !c.classList.contains('pedigree-fullscreen')&&!document.body.classList.contains('pedigree-fullscreen-active')&&!document.querySelector('.sidebar').inert&&b.getAttribute('aria-pressed')==='false'&&b.getAttribute('aria-label')==='Enter full screen'&&v.clientWidth===normal.width&&v.clientHeight===normal.height&&canvas.width===v.clientWidth&&canvas.height===v.clientHeight&&document.querySelector('.pedigree-controls .actions .help').textContent===normal.zoom})()`,&ready)
		if transientCDPContext(err){return false,nil};return ready,err
	}
	if e=b.wait(ctx,normalView);e!=nil{t.Fatalf("pedigree did not restore normal view: %v",e)}
	e=b.evaluate(ctx,`(()=>{document.querySelector('.pedigree-fullscreen-button').click();document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("fullscreen Escape failed: %v",e)}
	if e=b.wait(ctx,normalView);e!=nil{t.Fatalf("Escape did not restore normal view: %v",e)}
	// Re-centering on another dog must remember the expanded mode, while
	// correctly releasing and re-applying the old graph's inert state.
	e=b.evaluate(ctx,`(()=>{document.querySelector('.pedigree-fullscreen-button').click();document.querySelector('.pedigree-recenter[aria-label="Center pedigree on Shared sire"]').click();return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("fullscreen re-center failed: %v",e)}
	expandedDog:=func(name,hash string)func()(bool,error){
		return func()(bool,error){
			var ready bool
			err:=b.evaluate(ctx,fmt.Sprintf(`(()=>{const c=document.querySelector('#pedigree-graph-result'),v=document.querySelector('.pedigree-viewport'),canvas=document.querySelector('.pedigree-edges'),b=document.querySelector('.pedigree-fullscreen-button'),root=document.querySelector('.pedigree-node.selected .pedigree-name');return location.hash===%q&&root?.textContent===%q&&c.classList.contains('pedigree-fullscreen')&&document.body.classList.contains('pedigree-fullscreen-active')&&document.querySelector('.sidebar').inert&&b.getAttribute('aria-pressed')==='true'&&Math.abs(c.getBoundingClientRect().width-innerWidth)<2&&canvas.width===v.clientWidth&&canvas.height===v.clientHeight})()`,hash,name),&ready)
			if transientCDPContext(err){return false,nil};return ready,err
		}
	}
	if e=b.wait(ctx,expandedDog("Shared sire","#pedigree/2?up=2&down=1"));e!=nil{t.Fatalf("new selected dog not expanded: %v",e)}
	e=b.evaluate(ctx,`(()=>{document.querySelector('.pedigree-recenter[aria-label="Center pedigree on Example Boxer"]').click();return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("return to original dog failed: %v",e)}
	if e=b.wait(ctx,expandedDog("Example Boxer","#pedigree/1?up=2&down=1"));e!=nil{t.Fatalf("original dog not expanded: %v",e)}

	var submitted bool
	e=b.evaluate(ctx,`(()=>{document.querySelector('#pedigree-up').value='0';document.querySelector('#pedigree-down').value='0';document.querySelector('#pedigree-generation-form').requestSubmit();return true})()`,&submitted)
	if e!=nil||!submitted{t.Fatalf("generation controls failed: %v",e)}
	if e=b.wait(ctx,expandedDog("Example Boxer","#pedigree/1?up=0&down=0"));e!=nil{t.Fatalf("generation update should retain fullscreen: %v",e)}

	// Leaving the graph for the picker must release the body scroll lock,
	// inert state and remembered mode.
	e=b.evaluate(ctx,`(()=>{location.hash='#pedigree';return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("leaving graph failed: %v",e)}
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`!!document.querySelector('#pedigree-search-form')&&!document.body.classList.contains('pedigree-fullscreen-active')&&!document.querySelector('.sidebar').inert`,&ready)
		if transientCDPContext(err){return false,nil};return ready,err
	})
	if e!=nil{t.Fatalf("leaving graph did not restore normal view: %v",e)}
	e=b.evaluate(ctx,`(()=>{location.hash='#pedigree/1?up=0&down=0';return true})()`,&clicked)
	if e!=nil||!clicked{t.Fatalf("reopening graph failed: %v",e)}
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`location.hash==='#pedigree/1?up=0&down=0'&&document.querySelectorAll('.pedigree-node').length===1&&!!document.querySelector('.pedigree-node.selected')&&!document.querySelector('#pedigree-graph-result').classList.contains('pedigree-fullscreen')&&!document.body.classList.contains('pedigree-fullscreen-active')&&!document.querySelector('.sidebar').inert&&document.querySelector('.pedigree-fullscreen-button').getAttribute('aria-pressed')==='false'`,&ready)
		if transientCDPContext(err){return false,nil};return ready,err
	})
	if e!=nil{t.Fatalf("reopening from picker should start in normal mode: %v",e)}
}
