package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// BridgeScriptOptions configures the window.__AMADEUS_NATIVE__ bootstrap snippet.
type BridgeScriptOptions struct {
	Version    int
	Platform   string
	Token      string
	OS         string
	AppVersion string
	DeviceID   string
}

// NativeBridgeScript generates an idempotent JS snippet injected before page
// scripts in the NSGo WebView (appended after AutoLoginScript).
func NativeBridgeScript(opts BridgeScriptOptions) string {
	ver := opts.Version
	if ver <= 0 {
		ver = 1
	}
	platform := opts.Platform
	if platform == "" {
		platform = "linux"
	}
	osStr := opts.OS
	if osStr == "" {
		osStr = platform
	}
	appVer := opts.AppVersion
	if appVer == "" {
		appVer = "1.0.0"
	}

	meta := map[string]any{
		"version":  ver,
		"host":     "nsgo",
		"platform": platform,
		"token":    opts.Token,
		"info": map[string]any{
			"platform": platform,
			"os":       osStr,
			"version":  appVer,
			"deviceId": opts.DeviceID,
		},
		"capabilities": map[string]any{
			"notify":        true,
			"clipboard":     true,
			"camera":        false,
			"filePicker":    "none",
			"screenCapture": false,
			"inputControl":  false,
			"reminders":     true,
			"location":      false,
			"haptics":       false,
		},
	}
	metaJSON, _ := json.Marshal(meta)
	safeMeta := strings.ReplaceAll(string(metaJSON), "</", `<\/`)

	return fmt.Sprintf(`(function(){
try{
if(window.__AMADEUS_NATIVE__&&window.__AMADEUS_NATIVE__.host==="nsgo")return;
var meta=%s;
var seq=0;
var pending=Object.create(null);
window.__AMADEUS_NATIVE_LISTENERS__=window.__AMADEUS_NATIVE_LISTENERS__||[];
function dispatchEventPayload(ev,data){
  try{window.dispatchEvent(new CustomEvent("amadeus:native",{detail:{event:ev,data:data}}));}catch(_){}
  var list=window.__AMADEUS_NATIVE_LISTENERS__||[];
  for(var i=0;i<list.length;i++){try{list[i]({event:ev,data:data});}catch(_){}}
}
window.addEventListener("message",function(e){
  var msg=e&&e.data;
  if(typeof msg==="string"){try{msg=JSON.parse(msg);}catch(_){return;}}
  if(!msg||typeof msg!=="object")return;
  if(msg.event){dispatchEventPayload(msg.event,msg.data);return;}
  if(msg.id&&pending[msg.id]){
    var h=pending[msg.id];
    delete pending[msg.id];
    clearTimeout(h.timer);
    if(msg.ok){h.resolve(msg.result);}
    else{h.reject(new Error((msg.error&&msg.error.message)||"bridge error"));}
  }
});
window.addEventListener("amadeus:navigate",function(e){
  var p=e&&e.detail&&e.detail.path;
  if(typeof p==="string"&&p){
    try{window.history.pushState({},"",p);window.dispatchEvent(new PopStateEvent("popstate"));}catch(_){}
  }
});
meta.call=function(op,args){
  return new Promise(function(resolve,reject){
    if(!window.nsgo||typeof window.nsgo.postMessage!=="function"){
      reject(new Error("bridge unavailable"));
      return;
    }
    var id="nsgo-"+(++seq);
    var timer=setTimeout(function(){
      if(pending[id]){delete pending[id];reject(new Error("bridge timeout: "+op));}
    },15000);
    pending[id]={resolve:resolve,reject:reject,timer:timer};
    try{
      window.nsgo.postMessage(JSON.stringify({id:id,op:op,args:args||{}}));
    }catch(err){
      clearTimeout(timer);
      delete pending[id];
      reject(err);
    }
  });
};
window.__AMADEUS_NATIVE__=meta;
}catch(_){}
})();`, safeMeta)
}
