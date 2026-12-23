// devserver serves the UI in a browser, for development and tests only.
// Run from the project folder: EWAKE_DATA=/tmp/x.json go run ./cmd/devserver
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"

	"github.com/ewaldj/ewake/core"
)

const addr = "127.0.0.1:8765"

const shim = `<script>
const call=(m)=>async(...a)=>{const r=await fetch('/call/'+m,{method:'POST',body:JSON.stringify(a)});const j=await r.json();if(j.error)throw j.error;return j.result};
window.go={core:{Service:new Proxy({},{get:(_,m)=>call(m)})},main:{App:{OpenListFile:async()=>{throw 'File dialog only in the app'},OpenKeyFile:async()=>{throw 'File dialog only in the app'},SaveBackupFile:async()=>{throw 'File dialog only in the app'},OpenBackupFile:async()=>{throw 'File dialog only in the app'}}}};
window.runtime={BrowserOpenURL:u=>{window.opened=u},EventsOn:(n,f)=>{new EventSource('/events').onmessage=e=>f(JSON.parse(e.data))}};
</script>`

func main() {
	path := os.Getenv("EWAKE_DATA")
	if path == "" {
		log.Fatal("EWAKE_DATA must point to a test file")
	}
	svc, err := core.NewService(path)
	if err != nil {
		log.Fatal(err)
	}
	core.UseSecrets(svc, &core.MemorySecrets{})
	var mu sync.Mutex
	subs := map[chan core.Status]bool{}
	core.Run(context.Background(), svc, func(s core.Status) {
		mu.Lock()
		defer mu.Unlock()
		for c := range subs {
			select {
			case c <- s:
			default:
			}
		}
	})
	http.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		c := make(chan core.Status, 10000)
		mu.Lock()
		subs[c] = true
		mu.Unlock()
		defer func() { mu.Lock(); delete(subs, c); mu.Unlock() }()
		w.(http.Flusher).Flush()
		for {
			select {
			case s := <-c:
				b, _ := json.Marshal(s)
				fmt.Fprintf(w, "data: %s\n\n", b)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	http.HandleFunc("/call/", func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]any{}
		defer func() { json.NewEncoder(w).Encode(reply) }()
		m := reflect.ValueOf(svc).MethodByName(strings.TrimPrefix(r.URL.Path, "/call/"))
		var raw []json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || !m.IsValid() || len(raw) != m.Type().NumIn() {
			reply["error"] = "invalid call"
			return
		}
		var in []reflect.Value
		for i, a := range raw {
			v := reflect.New(m.Type().In(i))
			if err := json.Unmarshal(a, v.Interface()); err != nil {
				reply["error"] = err.Error()
				return
			}
			in = append(in, v.Elem())
		}
		for _, o := range m.Call(in) {
			if e, ok := o.Interface().(error); ok {
				reply["error"] = e.Error()
			} else if o.Type().String() != "error" {
				reply["result"] = o.Interface()
			}
		}
	})
	files := http.FileServer(http.Dir("frontend"))
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/" {
			files.ServeHTTP(w, r)
			return
		}
		b, err := os.ReadFile("frontend/index.html")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.Replace(string(b), "<head>", "<head>"+shim, 1))
	})
	log.Println("http://" + addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
