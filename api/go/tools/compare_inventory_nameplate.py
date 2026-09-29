"""Real Django nameplate responses/payloads, replayed through Go with no provider I/O."""
import base64
import hashlib
import io
import json
import os
import subprocess
import tempfile
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed,dsn,redis_url):
    from core.models import CoreSettings
    from django.core.cache import cache
    from django.core.files.uploadedfile import SimpleUploadedFile
    from django.db import connection
    from PIL import Image
    from rest_framework.test import APIClient
    assert urlparse(dsn).hostname in ("localhost","127.0.0.1","::1")
    assert urlparse(redis_url).hostname in ("localhost","127.0.0.1","::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    seed()
    images={}
    for fmt in ("PNG","JPEG","GIF","WEBP"):
        buf=io.BytesIO()
        Image.new("RGB",(2,2),(128,0,255)).save(buf,format=fmt)
        images[fmt]=buf.getvalue()
    completion={"choices":[{"message":{"content":'{"manufacturer":"Example","serial_number":"SN-1","category_guess":"printer","ignored":true}'}}]}
    vectors=[]
    cases=[]
    for fmt in images:
        cases.append((fmt,"minimax" if fmt=="WEBP" else "openai",images[fmt],"image/"+fmt.lower(),completion))
    for content in ('<think>reason</think> ```json\n{"model_name":"X","category_guess":"bogus"}\n```','none','{bad}','{"manufacturer":1}{"manufacturer":2}','{"manufacturer":false,"other_info":[1,"x"],"category_guess":"nas"}'):
        cases.append(("content","openai",images["PNG"],"image/png",{"choices":[{"message":{"content":content}}]}))
    for reply in ({"error":{"message":"Mock provider failure"}},{"error":"Mock error"},{}, {"choices":[]}):
        cases.append(("response","openai",images["PNG"],"image/png",reply))
    cases += [("missing","openai",None,None,completion),("invalid","openai",b"not an image","image/png",completion),("type","openai",images["PNG"],"text/plain",completion),("spoof","openai",images["PNG"],"image/jpeg",completion),("truncated","openai",images["PNG"][:40],"image/png",completion),("unconfigured","openai",images["PNG"],"image/png",completion),("unconfigured","minimax",images["PNG"],"image/png",completion)]
    try:
        for label,provider,data,media,reply in cases:
            cache.clear()
            token="" if label=="unconfigured" else "nameplate-fixture-token"
            core={"ai_provider":provider,"open_ai_token":token,"minimax_token":token,"open_ai_model":"mock-openai","minimax_model":"mock-minimax"}
            CoreSettings.objects.filter(pk=1).update(**core)
            client=APIClient()
            client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(b"contract-user-1").hexdigest())
            payload={}
            if data is not None:payload["image"]=SimpleUploadedFile("plate.bin",data,content_type=media)
            class Response:
                status_code=200
                def json(self):return reply
            with patch("qdt_inventory.views.requests.post",return_value=Response()) as mocked:
                response=client.post("/qdt_inventory/extract-nameplate/",payload,format="multipart")
                captured=mocked.call_args.kwargs["json"] if mocked.called else None
            vectors.append({"label":label,"core":core,"data":base64.b64encode(data).decode() if data is not None else None,"media":media,"reply":reply,"payload":captured,"status":response.status_code,"body":json.loads(response.content)})
        with tempfile.NamedTemporaryFile(mode="w",suffix=".json") as file:
            json.dump(vectors,file);file.flush()
            result=subprocess.run(["go","test","-race","./internal/httpapi","-run","^TestInventoryNameplate","-count=1"],env=os.environ|{"TRMM_NAMEPLATE_TEST_DSN":dsn,"TRMM_NAMEPLATE_TEST_REDIS":redis_url,"TRMM_NAMEPLATE_TEST_VECTORS":file.name},capture_output=True,text=True,timeout=180)
            assert result.returncode==0,result.stdout+result.stderr
        print(f"Inventory nameplate: {len(vectors)} Django response/payload contracts plus Go safety/rate-limit tests passed")
    finally:
        seed()
