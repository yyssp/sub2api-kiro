import json,threading,time,hashlib
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
state={'mode':'normal','audit':0,'upstream':0,'hashes':[]}
lock=threading.Lock()
categories=['harassment','harassment/threatening','hate','hate/threatening','illicit','illicit/violent','self-harm','self-harm/intent','self-harm/instructions','sexual','sexual/minors','violence','violence/graphic']
class Handler(BaseHTTPRequestHandler):
 def log_message(self,*a):pass
 def respond(self,status,value,ct='application/json'):
  raw=value.encode()if isinstance(value,str)else json.dumps(value).encode();self.send_response(status);self.send_header('Content-Type',ct);self.send_header('Content-Length',str(len(raw)));self.end_headers();self.wfile.write(raw)
 def do_GET(self):
  with lock:self.respond(200,dict(state))
 def do_POST(self):
  self.path=self.path.split('?',1)[0]
  raw=self.rfile.read(int(self.headers.get('Content-Length','0')));body=json.loads(raw or b'{}')
  if self.path=='/control':
   with lock:state.update(body)
   return self.respond(200,{'ok':True})
  if self.path in('/v1/moderations','/v1/systemone'):
   with lock:state['audit']+=1;mode=state['mode']
   if mode=='rate':
    self.send_response(429);self.send_header('Retry-After','1');self.send_header('Content-Length','0');self.end_headers();return
   if mode=='denied':return self.respond(401,{'error':{'message':'sandbox invalid audit key'}})
   if mode=='fail':return self.respond(503,{'error':{'message':'sandbox audit unavailable'}})
   if mode=='invalid':return self.respond(200,{'model':'invalid','results':[]})
   if mode=='slow':time.sleep(1)
   text=json.dumps(body,ensure_ascii=False);risk='AUDIT_RISK_CANARY' in text
   if self.path=='/v1/systemone':return self.respond(200,{'model':'jev-sandbox','answers':{k:{'type':'noul','noul':0.99 if risk else 0.01}for k in body['questions']}})
   return self.respond(200,{'model':'sandbox-moderator','results':[{'flagged':risk,'category_scores':{k:(0.8 if mode=='borderline' else 0.99) if (risk or mode=='borderline') and k=='sexual' else 0.01 for k in categories}}]})
  if self.path.endswith('/messages'):
   with lock:state['upstream']+=1;state['hashes'].append(hashlib.sha256(raw).hexdigest())
   if body.get('stream'):
    frames=[{'type':'message_start','message':{'id':'msg_sandbox','type':'message','role':'assistant','model':body['model'],'content':[],'usage':{'input_tokens':7,'output_tokens':0}}},{'type':'content_block_start','index':0,'content_block':{'type':'text','text':''}},{'type':'content_block_delta','index':0,'delta':{'type':'text_delta','text':'OK'}},{'type':'content_block_stop','index':0},{'type':'message_delta','delta':{'stop_reason':'end_turn','stop_sequence':None},'usage':{'output_tokens':1}},{'type':'message_stop'}]
    return self.respond(200,''.join('event: '+f['type']+'\ndata: '+json.dumps(f)+'\n\n'for f in frames),'text/event-stream')
   return self.respond(200,{'id':'msg_sandbox','type':'message','role':'assistant','model':body['model'],'content':[{'type':'text','text':'OK'}],'stop_reason':'end_turn','stop_sequence':None,'usage':{'input_tokens':7,'output_tokens':1}})
  self.respond(404,{'error':{'message':'unknown sandbox endpoint'}})
ThreadingHTTPServer(('0.0.0.0',8080),Handler).serve_forever()
