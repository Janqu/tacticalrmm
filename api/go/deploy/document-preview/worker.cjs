'use strict';
const http=require('node:http');
const fs=require('node:fs/promises');
const os=require('node:os');
const path=require('node:path');
const {execFile}=require('node:child_process');
const {promisify}=require('node:util');
const {wordBlob}=require('./word.cjs');
const execute=promisify(execFile),socket=process.env.PREVIEW_SOCKET||'/run/doc-preview/render.sock';
let busy=false;
function reply(res,status,message){res.writeHead(status,{'Content-Type':'text/plain; charset=utf-8','Cache-Control':'no-store'});res.end(message);}
const server=http.createServer(async(req,res)=>{
 if(req.method==='GET'&&req.url==='/health'){reply(res,200,'ok');return;}
 if(req.method!=='POST'||req.url!=='/render'){reply(res,404,'Not found');return;}
 if(busy){reply(res,503,'Die Seitenansicht ist gerade ausgelastet. Bitte erneut versuchen.');return;}
 busy=true;let directory;
 try{
  const chunks=[];let length=0;
  for await(const chunk of req){length+=chunk.length;if(length>3*1024*1024){reply(res,413,'Dokument zu groß.');return;}chunks.push(chunk);}
  let record;try{record=JSON.parse(Buffer.concat(chunks));}catch{reply(res,400,'Ungültiges Dokument.');return;}
  if(record.body_format!=='tiptap'||typeof record.body!=='string'||record.body.length>2*1024*1024||typeof record.title!=='string'||record.title.length>300){reply(res,400,'Ungültiges Dokument.');return;}
  // Only closed, authenticated article JSON enters this socket. Arbitrary files
  // and raw DOCX uploads are not accepted; the common exporter builds the file.
  directory=await fs.mkdtemp(path.join(os.tmpdir(),'qdt-pages-'));
  const blob=await wordBlob(record);await fs.writeFile(path.join(directory,'document.docx'),Buffer.from(await blob.arrayBuffer()));
  await execute('/usr/bin/timeout',['--kill-after=2s','18s','/usr/bin/libreoffice','-env:UserInstallation=file://'+path.join(directory,'profile'),'--headless','--nologo','--nodefault','--nolockcheck','--nofirststartwizard','--convert-to','pdf:writer_pdf_Export','--outdir',directory,path.join(directory,'document.docx')],{timeout:22000,maxBuffer:128*1024,env:{PATH:'/usr/bin:/bin',HOME:directory,TMPDIR:directory,LANG:'C.UTF-8',SAL_USE_VCLPLUGIN:'svp'}});
  const pdf=await fs.readFile(path.join(directory,'document.pdf'));
  if(pdf.length>12*1024*1024||pdf.subarray(0,5).toString()!=='%PDF-')throw Error('Invalid output');
  res.writeHead(200,{'Content-Type':'application/pdf','Cache-Control':'no-store','Content-Length':pdf.length});res.end(pdf);
 }catch{if(!res.headersSent)reply(res,503,'Die Seitenansicht konnte nicht berechnet werden. Bitte später erneut versuchen.');}
 finally{if(directory)await fs.rm(directory,{recursive:true,force:true});busy=false;}
});
server.requestTimeout=25000;server.headersTimeout=10000;server.maxConnections=4;
(async()=>{await fs.rm(socket,{force:true});server.listen(socket,async()=>{await fs.chmod(socket,0o660);console.log('Document preview ready');});})();
process.on('SIGTERM',()=>server.close(()=>process.exit(0)));
