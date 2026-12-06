"""Prepare public isolated fixtures without production config, credentials or originals."""
import json,pathlib
root=pathlib.Path(__file__).resolve().parent;repo=root.parents[3]
for source,target in [('moderation_k1_transfer_policy.json','candidate.json'),('moderation_k1_transfer_cases.json','boundary-cases.json')]:
 value=json.loads((repo/'backend/internal/service/testdata'/source).read_text());(root/target).write_text(json.dumps(value,ensure_ascii=False,indent=2)+'\n')
print(json.dumps({'rules':len(json.loads((root/'candidate.json').read_text())['local_rules']),'cases':len(json.loads((root/'boundary-cases.json').read_text())),'production_reads':0,'production_writes':0}))
