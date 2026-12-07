#!/usr/bin/env python3
"""Explicit loopback model stand-in; no external egress."""
import http.server,json,threading,time
from pathlib import Path
lock=threading.Lock();facts={'ai':0}
def count(kind):
 with lock:
  facts[kind]+=1
  Path('/root/core-standins.json').write_text(json.dumps(facts))
class Model(http.server.BaseHTTPRequestHandler):
 def do_POST(self):
  assert self.path=='/api/chat'
  data=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
  time.sleep(.1);count('ai')
  result={'model':data['model'],'message':{'role':'assistant','content':json.dumps({'summary':'Deterministic bounded loopback summary'})},'done':True,'prompt_eval_count':10,'eval_count':5}
  raw=json.dumps(result).encode();self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(raw)));self.end_headers();self.wfile.write(raw)
 def log_message(self,*args):pass
http.server.ThreadingHTTPServer(('127.0.0.1',11434),Model).serve_forever()
