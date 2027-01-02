package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// BridgeScriptOptions configures the window.__AMADEUS_NATIVE__ bootstrap snippet.
type BridgeScriptOptions struct {
	Ticket, Origin         string
	UIProof                string
	Version                int
	Platform               string
	Token                  string
	OS                     string
	AppVersion             string
	AppBuild               string
	DeviceID               string
	BackendMode            string
	ProfileID              string
	ProfileName            string
	ProviderKind           string
	SupportsVoiceInput     bool
	SupportsTTS            bool
	TTSMode                string
	AndroidHost            bool
	PetSupported           bool
	ScreenCaptureSupported bool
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
		appVer = appVersion
	}
	buildStr := opts.AppBuild
	if buildStr == "" {
		buildStr = appBuild
	}
	isMobile := platform == "ios" || platform == "android"
	isDesktop := platform == "macos" || platform == "windows" || platform == "linux"

	supportsVoice := opts.SupportsVoiceInput
	supportsTTS := opts.SupportsTTS
	// Preserve sensible defaults when callers leave capability booleans unset
	// alongside an empty ProviderKind (e.g. legacy callers/tests).
	if opts.ProviderKind == "" {
		supportsVoice = true
		supportsTTS = true
	}

	meta := map[string]any{
		"version":  ver,
		"host":     "nsgo",
		"platform": platform,
		"token":    opts.Token,
		"info": map[string]any{
			"platform":           platform,
			"os":                 osStr,
			"version":            appVer,
			"build":              buildStr,
			"deviceId":           opts.DeviceID,
			"backendMode":        opts.BackendMode,
			"profileId":          opts.ProfileID,
			"profileName":        opts.ProfileName,
			"providerKind":       opts.ProviderKind,
			"supportsVoiceInput": supportsVoice,
			"supportsTts":        supportsTTS,
			"ttsMode":            opts.TTSMode,
		},
		"capabilities": map[string]any{
			"mediaLease": true, "quoteProjection": true,
			"notify":        true,
			"clipboard":     true,
			"camera":        true,
			"filePicker":    "bridge",
			"fileDrop":      isDesktop,
			"desktopPet":    isDesktop && opts.PetSupported,
			"mobileOverlay": platform == "android" && opts.PetSupported,
			"appWidgets":    platform == "android" || platform == "ios",
			"callPip":       platform == "android" && opts.AndroidHost,
			"videoWatch":    platform == "android" && opts.AndroidHost,
			"screenCapture": (isDesktop || platform == "android") && opts.ScreenCaptureSupported,
			"inputControl":  false,
			"reminders":     true,
			"location":      true,
			"haptics":       isMobile,
			"statusBar":     isMobile,
			"backButton":    platform == "android",
			"keyboard":      isMobile,
			"apkUpdate":     platform == "android",
			"nativeUpdater": true,
			"androidHost":   opts.AndroidHost,
		},
	}
	metaJSON, _ := json.Marshal(meta)
	safeMeta := strings.ReplaceAll(string(metaJSON), "</", `<\/`)

	return fmt.Sprintf(`(function(){
try{
if(window.__AMADEUS_NATIVE__&&window.__AMADEUS_NATIVE__.host==="nsgo")return;
if(window!==window.top||(%q&&location.origin!==%q))return;
var meta=%s;
var ticket=%q;
var pageID=String(Date.now());
try{pageID=Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");}catch(_){}
var proof=%q;
var gestureUntil=0, publicGesture="";
window.addEventListener("click",function(e){
  if(!e.isTrusted)return;
  gestureUntil=performance.now()+4000;
  var button=e.target && e.target.closest && e.target.closest("button[data-public-operation]");
  publicGesture=button && button.dataset.publicOperation || "";
},true);
var seq=0;
var pending=Object.create(null);
window.addEventListener("message",function(e){
  if(e.source&&e.source!==window)return;
  var msg=e&&e.data;
  if(typeof msg==="string"){try{msg=JSON.parse(msg);}catch(_){return;}}
  if(!msg||typeof msg!=="object")return;
  if(msg.event){
    if(msg.event==="backend.changed"&&msg.data&&typeof msg.data==="object"&&meta.info){
      var d=msg.data;
      if(typeof d.mode==="string")meta.info.backendMode=d.mode;
      if(typeof d.profileId==="string")meta.info.profileId=d.profileId;
      if(typeof d.profileName==="string")meta.info.profileName=d.profileName;
      if(typeof d.kind==="string")meta.info.providerKind=d.kind;
      if(typeof d.supportsVoiceInput==="boolean")meta.info.supportsVoiceInput=d.supportsVoiceInput;
      if(typeof d.supportsTts==="boolean")meta.info.supportsTts=d.supportsTts;
      if(typeof d.ttsMode==="string")meta.info.ttsMode=d.ttsMode;
    }
    if(msg.event==="host.ready"&&msg.data&&typeof msg.data==="object"&&meta.capabilities){
      var hc=msg.data;
      if(typeof hc.androidHost==="boolean")meta.capabilities.androidHost=hc.androidHost;
      if(typeof hc.callPip==="boolean")meta.capabilities.callPip=hc.callPip;
      if(typeof hc.videoWatch==="boolean")meta.capabilities.videoWatch=hc.videoWatch;
      if(typeof hc.screenCapture==="boolean")meta.capabilities.screenCapture=hc.screenCapture;
    }
    return;
  }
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
if(ticket)meta.postV2=function(raw){
  var packet=JSON.parse(raw);
  if(packet.v!==2||packet.kind!=="request")throw Error("invalid frame");
  if("ticket" in packet||"uiProof" in packet)throw Object.assign(Error("invalid proof"),{code:"DENIED"});
  var local={ticket:ticket};
  var op=packet.op;
  var screenOnce=op==="device.status"&&packet.payload&&packet.payload.screenOnce===true;
  if(screenOnce||op==="ability.execute"||op==="ability.resolve"||op==="ability.setPolicy"||op==="bridge.writer"||op==="appUpdate.install"||op==="appUpdate.downloadAndInstall"){
    var route=location.hash.slice(1).split("?")[0]||location.pathname;
    if(document.hidden||!gestureUntil||performance.now()>gestureUntil||(op==="ability.setPolicy"&&route!=="/settings/abilities"&&route!=="/permissions"))throw Object.assign(Error("请在本机页面点击操作"),{code:"DENIED"});
    if(op==="ability.execute"){
      if(route!=="/settings/abilities"||!publicGesture||packet.payload.operation!==publicGesture)throw Object.assign(Error("请核对本次操作"),{code:"DENIED"});
      publicGesture="";
    }
    if(screenOnce)gestureUntil=0;
    local.uiProof=proof;
  }
  // Keep original keys and number lexemes for the host's strict decoder.
  var data=raw.slice(0,raw.lastIndexOf("}"))+","+JSON.stringify(local).slice(1);
  if(new TextEncoder().encode(data).length>65536)throw Object.assign(Error("FRAME_TOO_LARGE"),{code:"FRAME_TOO_LARGE"});
  window.nsgo.postMessage(data);
};
meta.call=function(op,args){
  return new Promise(function(resolve,reject){
    if(!window.nsgo||typeof window.nsgo.postMessage!=="function"){
      reject(new Error("bridge unavailable"));
      return;
    }
    var id="nsgo-"+pageID+"-"+(++seq);
    var timeoutMs=(op==="file.pickImages"||op==="file.pickFiles"||op==="camera.takePhoto"||op==="appUpdate.downloadAndInstall"||op==="appUpdate.install"||op==="overlay.requestPermission")?300000:((op==="ability.resolve"||op==="permission.request"||op==="notification.request")?150000:(op==="screen.lookOnce"?105000:(op==="appUpdate.check"?45000:20000)));
    var timer=setTimeout(function(){
      if(pending[id]){delete pending[id];reject(new Error("bridge timeout: "+op));}
    },timeoutMs);
    pending[id]={resolve:resolve,reject:reject,timer:timer};
    try{
      var packet={id:id,op:op,args:args||{}};
      if(op==="quote.sync"||(op==="stage.syncState"&&args&&(args.contact||args.stateSubject))||(op==="alarm.sync"&&args&&args.appointment))packet.uiProof=proof;
      if(op==="diagnostics.local"){
        packet.args=JSON.parse(JSON.stringify(packet.args));
        if((location.hash.slice(1).split("?")[0]||location.pathname)!=="/settings")throw new Error("请在本机设置中操作");
        if(packet.args.action!=="status"){
          if(document.hidden||!gestureUntil||performance.now()>gestureUntil)throw new Error("请在本机页面点击操作");
          gestureUntil=0;
        }
        packet.uiProof=proof;
      }
      if(op==="profile.data"){
        packet.args=JSON.parse(JSON.stringify(packet.args));
        var action=packet.args.action;
        if(["progress","claim","grant","approve","write","resume","close","delete","clear","choose","pause"].includes(action)){
          if(document.hidden||!gestureUntil||performance.now()>gestureUntil)throw new Error("请在本机页面点击操作");
          if(["claim","grant","approve","write","clear"].includes(action)&&(location.hash.slice(1).split("?")[0]||location.pathname)!=="/memory")throw new Error("请在记忆页面操作");
        }
        packet.uiProof=proof;
      }
      if(ticket&&op==="system.capabilities"){
        packet.ticket=ticket;
        packet.account=localStorage.getItem("CapacitorStorage.userId")||"";
      }
      var screenOnce=op==="device.status"&&packet.args.screenOnce===true;
      if(screenOnce||op==="screen.lookOnce"||op==="ability.resolve"||op==="ability.setPolicy"||op==="videoWatch.lease"){
        var route=location.hash.slice(1).split("?")[0]||location.pathname;
        if(document.hidden||!gestureUntil||performance.now()>gestureUntil||(op==="ability.setPolicy"&&route!=="/settings/abilities"&&route!=="/permissions"))throw new Error("请在本机页面点击操作");
        if(screenOnce||op==="screen.lookOnce"||op==="videoWatch.lease")gestureUntil=0;
        packet.uiProof=proof;
      }
      window.nsgo.postMessage(JSON.stringify(packet));
    }catch(err){
      clearTimeout(timer);
      delete pending[id];
      reject(err);
    }
  });
};
window.__AMADEUS_NATIVE__=meta;
}catch(_){}
})();`, opts.Origin, opts.Origin, safeMeta, opts.Ticket, opts.UIProof)
}
