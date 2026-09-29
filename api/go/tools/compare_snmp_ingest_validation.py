"""Reference vectors from the actual DRF poll serializer; no network or DB writes."""
import copy
import json
import os
import subprocess
import tempfile


def run():
    from qdt_snmp.serializers import SnmpIngestSerializer
    base={"id":1,"reachable":True}
    cases=[None,{},"text",1,[],[None],[1],[[]],[{}], [base]*1000,[base]*1001]
    for field,values in {
        "id":[None,True,False,-1,0,1.0,1.5,"1.0"," 2 ","bad","1e3","9"*1001],
        "reachable":[None,0,1,0.0,1.0,2,"TRUE","no","off","on","false","bad",[]],
        "model_name":[None,"",123,True,[]," x ","ä"*255,"ä"*256,"null\0"],
        "serial":[None," x ",{},"x"*256],
        "error":[None,"",3,"x"*2000,"x"*2001],
        "metrics":[None,[],"text",{}, {"":1},{"zero":None,"value":"1.2","boolean":True},{"x":"NaN"},{"x":"Infinity"},{"x":"1e999"},{"x":False},{"x":{}},{"x":[]},{"x":"1_000.0"},{"x":"bad"},{"x":"9"*1001},{"ä"*100:1},{"ä"*101:1},{str(i):i for i in range(64)},{str(i):i for i in range(65)}],
    }.items():
        cases += [[base|{field:value}] for value in values]
    cases += [[base|{"reachable":False,"metrics":{"x":"NaN"}}],[base|{"unknown":"ignored"}], [base,{}]]
    snapshot={"ports":[],"poe_ports":[],"poe_power":[],"incomplete":False}
    snapshots=[None,[],{},snapshot,snapshot|{"extra":0},snapshot|{"incomplete":0},snapshot|{"incomplete":None},snapshot|{"ports":None}]
    port={"index":1,"name":"uplink","in_octets":"18446744073709551615","out_octets":"00000000000000000000"}
    snapshots += [snapshot|{"ports":[port]},snapshot|{"ports":[port,port]},snapshot|{"ports":[{"index":i+1,"name":""} for i in range(256)]},snapshot|{"ports":[{"index":i+1,"name":""} for i in range(257)]}]
    for field,values in {
        "index":[0,-1,True,1.0,2147483647,2147483648,"1"],"name":[None,1,"ä"*255,"ä"*256],
        "alias":["",None],"admin_status":[0,1,3,4,True,1.0],"oper_status":[0,7,8],
        "in_octets":[0,"", "18446744073709551616","000000000000000000000","-1","1.0"],
        "if_type":[0,4294967295,4294967296,1.0,True],"speed_mbps":[0,-1],"unexpected":[1],
    }.items():snapshots += [snapshot|{"ports":[port|{field:value}]} for value in values]
    for table,row in (("poe_ports",{"group":1,"port":2,"status":6}),("poe_power",{"group":1,"watts":4294967295})):
        snapshots += [snapshot|{table:[row]},snapshot|{table:[row,row]},snapshot|{table:[row|{"extra":1}]}]
        for field in row:
            snapshots += [snapshot|{table:[row|{field:value}]} for value in (None,False,-1,1.0,4294967296)]
    cases += [[base|{"switch_snapshot":value}] for value in snapshots]
    vectors=[]
    for case in cases:
        serializer=SnmpIngestSerializer(data=copy.deepcopy(case),many=True,max_length=1000)
        valid=serializer.is_valid()
        normalized=[]
        if valid:
            for row in serializer.validated_data:
                normalized.append({"id":row["id"],"reachable":row["reachable"],"model_name":row.get("model_name"),"serial":row.get("serial"),"error":row.get("error"),"metrics":[{"name":key,"value":value} for key,value in row.get("metrics",{}).items()],"switch_snapshot":row.get("switch_snapshot")})
        vectors.append({"body":json.dumps(case),"rows":normalized if valid else None,"problems":None if valid else serializer.errors})
    with tempfile.NamedTemporaryFile(mode="w",suffix=".json") as file:
        json.dump(vectors,file);file.flush()
        result=subprocess.run(["go","test","-race","./internal/httpapi","-run","^TestSNMPIngestValidation","-count=1"],env=os.environ|{"TRMM_SNMP_INGEST_VECTORS":file.name},text=True,capture_output=True,timeout=180)
        assert result.returncode==0,result.stdout+result.stderr
    print(f"SNMP ingest validation: {len(vectors)} actual DRF parity vectors plus native boundary checks passed")
