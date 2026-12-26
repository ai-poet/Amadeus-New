package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// BridgeScriptOptions configures the window.__AMADEUS_NATIVE__ bootstrap snippet.
type BridgeScriptOptions struct {
	Version     int
	Platform    string
	Token       string
	OS          string
	AppVersion  string
	AppBuild    string
	DeviceID    string
	BackendMode string
	AndroidHost bool
}

// NativeBridgeScript generates an idempotent JS snippet injected before page
// scripts in the NSGo WebView.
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
		appVer = "2.0.0"
	}
	appBuild := opts.AppBuild
	if appBuild == "" {
		appBuild = "200"
	}
	isMobile := platform == "ios" || platform == "android"

	meta := map[string]any{
		"version":  ver,
		"host":     "nsgo",
		"platform": platform,
		"token":    opts.Token,
		"info": map[string]any{
			"platform":    platform,
			"os":          osStr,
			"version":     appVer,
			"build":       appBuild,
			"deviceId":    opts.DeviceID,
			"backendMode": opts.BackendMode,
		},
		"capabilities": map[string]any{
			"notify":        true,
			"clipboard":     true,
			"camera":        true,
			"filePicker":    "bridge",
			"screenCapture": false,
			"inputControl":  false,
			"reminders":     true,
			"location":      true,
			"haptics":       isMobile,
			"statusBar":     isMobile,
			"backButton":    platform == "android",
			"keyboard":      isMobile,
			"apkUpdate":     platform == "android",
			"androidHost":   opts.AndroidHost,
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
window.addEventListener("message",function(e){
  var msg=e&&e.data;
  if(typeof msg==="string"){try{msg=JSON.parse(msg);}catch(_){return;}}
  if(!msg||typeof msg!=="object")return;
  if(msg.event){return;}
  if(msg.id&&pending[msg.id]){
    var h=pending[msg.id];
    delete pending[msg.id];
    clearTimeout(h.timer);
    if(msg.ok){h.resolve(msg.result);}
    else{var err=new Error((msg.error&&msg.error.message)||"bridge error");if(msg.error&&msg.error.code){err.code=msg.error.code;}h.reject(err);}
  }
});
window.addEventListener("amadeus:navigate",function(e){
  var p=e&&e.detail&&e.detail.path;
  if(typeof p==="string"&&p){
    try{var target="#"+p;if(window.location.hash!==target){window.location.hash=target;}}catch(_){}
  }
});
meta.call=function(op,args){
  return new Promise(function(resolve,reject){
    if(!window.nsgo||typeof window.nsgo.postMessage!=="function"){
      reject(new Error("bridge unavailable"));
      return;
    }
    var id="nsgo-"+(++seq);
    var timeoutMs=(op==="file.pickImages"||op==="file.pickFiles"||op==="camera.takePhoto"||op==="appUpdate.downloadAndInstall")?300000:20000;
    var timer=setTimeout(function(){
      if(pending[id]){delete pending[id];reject(new Error("bridge timeout: "+op));}
    },timeoutMs);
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
