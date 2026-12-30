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
		case "/api/dogs/1/pedigree":
			g:=pedigreeGraph{RootID:1,Nodes:[]graphNode{root},Edges:[]graphEdge{}}
			if r.URL.Query().Get("up")!="0" {
				g.Nodes=append(g.Nodes,graphNode{Dog:Dog{ID:2,Name:"Shared sire"},AncestorDepth:1},graphNode{Dog:Dog{ID:3,Name:"Dam"},AncestorDepth:1})
				g.Edges=append(g.Edges,graphEdge{2,1,"sire"},graphEdge{3,1,"dam"},graphEdge{2,3,"sire"})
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
	if e=b.call(ctx,b.session,"Page.navigate",map[string]string{"url":server.URL+"/#pedigree/1?up=2&down=1"},nil);e!=nil{t.Fatal(e)}
	// Confirm that all four real cards appear, the shared sire is only once,
	// layout coordinates apply despite CSP, and the canvas paints connections.
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`(()=>{const cards=[...document.querySelectorAll('.pedigree-node')],canvas=document.querySelector('.pedigree-edges');if(cards.length!==4||!canvas||!canvas.width||!canvas.height)return false;const sire=cards.filter(x=>x.querySelector('.pedigree-name')?.textContent==='Shared sire');const root=document.querySelector('.pedigree-node.selected');return sire.length===1&&parseFloat(sire[0].style.top)<parseFloat(root.style.top)&&canvas.getContext('2d').getImageData(0,0,canvas.width,canvas.height).data.some((n,i)=>i%4===3&&n>0)})()`,&ready)
		if transientCDPContext(err){return false,nil}
		return ready,err
	})
	if e!=nil{t.Fatalf("pedigree graph did not render: %v",e)}
	var submitted bool
	e=b.evaluate(ctx,`(()=>{document.querySelector('#pedigree-up').value='0';document.querySelector('#pedigree-down').value='0';document.querySelector('#pedigree-generation-form').requestSubmit();return true})()`,&submitted)
	if e!=nil||!submitted{t.Fatalf("generation controls failed: %v",e)}
	e=b.wait(ctx,func()(bool,error){
		var ready bool
		err:=b.evaluate(ctx,`location.hash==='#pedigree/1?up=0&down=0'&&document.querySelectorAll('.pedigree-node').length===1&&!!document.querySelector('.pedigree-node.selected')`,&ready)
		if transientCDPContext(err){return false,nil}
		return ready,err
	})
	if e!=nil{t.Fatalf("generation controls did not update graph: %v",e)}
}
