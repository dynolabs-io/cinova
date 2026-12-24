package handlers

import (
	"fmt"
	"net/http"
	"unicode"

	"github.com/go-chi/chi/v5"
)

// ServeEmbed handles GET /api/v1/embed/{key}
// Returns an HTML page with a full-viewport YouTube iframe.
// Serving from a real HTTPS origin (api.cinova.openova.io) allows YouTube embedding
// without Error 153/152 — identical to what the catalog page does on Safari.
func ServeEmbed(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	for _, c := range key {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '-' && c != '_' {
			http.Error(w, "invalid key", http.StatusBadRequest)
			return
		}
	}
	mute := "0"
	if r.URL.Query().Get("mute") == "1" {
		mute = "1"
	}
	controls := "1"
	if r.URL.Query().Get("controls") == "0" {
		controls = "0"
	}
	// autoplay=0 → player initialises and buffers but does not call playVideo().
	// The React Native WebView injects playVideo()/pauseVideo() via JS when the
	// item becomes active/inactive, enabling instant play on swipe (preload pattern).
	autoplay := r.URL.Query().Get("autoplay") != "0"

	onReady := `if(window.ReactNativeWebView){window.ReactNativeWebView.postMessage(JSON.stringify({type:'playerReady'}));}`
	if autoplay {
		onReady += `e.target.playVideo();`
	}
	// onStateChange: notify RN with current video key, loop on end
	onStateChange := `if(e.data===1){` +
		`if(window.ReactNativeWebView){window.ReactNativeWebView.postMessage(JSON.stringify({type:'playerPlaying',videoKey:currentKey}));}}` +
		`else if(e.data===0){e.target.seekTo(0);e.target.playVideo();}`

	html := `<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1">` +
		`<style>*{margin:0;padding:0;box-sizing:border-box;}` +
		`html,body{width:100%;height:100%;background:transparent;overflow:hidden;}` +
		`#p,#p iframe{position:absolute;top:0;left:0;width:100%!important;height:100%!important;border:none;}` +
		`</style></head><body><div id="p"></div>` +
		`<script>` +
		`var player;var currentKey='` + key + `';` +
		`var s=document.createElement('script');s.src='https://www.youtube.com/iframe_api';document.head.appendChild(s);` +
		`function pauseAll(){if(player&&player.pauseVideo){player.pauseVideo();}}` +
		`function playAll(){if(player&&player.playVideo){player.playVideo();}}` +
		`function switchVideo(key){currentKey=key;if(player&&player.loadVideoById){player.loadVideoById(key);}}` +
		`function onYouTubeIframeAPIReady(){` +
		`player=new YT.Player('p',{videoId:'` + key + `',` +
		`playerVars:{autoplay:1,mute:` + mute + `,controls:` + controls + `,rel:0,modestbranding:1,playsinline:1},` +
		`events:{onReady:function(e){` + onReady + `},onStateChange:function(e){` + onStateChange + `}}});}` +
		`</script></body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, html)
}
