#!/usr/bin/env python3
# A stand-in for the model's process, in place of its python: a word per piece of audio. With a file
# "die" or "hang" beside it, it does that once, at the second piece.
import json,os,sys,time,base64
here=os.path.dirname(os.path.abspath(__file__))
def once(name):
    p=os.path.join(here,name)
    if os.path.exists(p): os.remove(p); return True
n=0; heard={}
print('{"ready":true}',flush=True)
for l in sys.stdin:
    m=json.loads(l); id=m["id"]
    if m.get("audio"):
        n+=1; heard[id]=heard.get(id,0)+len(base64.b64decode(m["audio"]))
        if n==2 and once("die"): sys.exit(1)
        if n==2 and once("hang"): time.sleep(60)
        print(json.dumps({"id":id,"text":" слово"}),flush=True)
    if m.get("end"): print(json.dumps({"id":id,"text":" %d, клод."%heard.get(id,0),"done":True}),flush=True)
