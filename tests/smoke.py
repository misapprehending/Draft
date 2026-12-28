"""Optional Windows console integration test. Run with DraftService stopped."""
import http.server
import json
import pathlib
import sys
import subprocess
import struct
import tempfile
import threading
import time
import uuid

root = pathlib.Path(__file__).resolve().parents[1] / "dist"
data = bytes(range(256)) * 45000

class Origin(http.server.BaseHTTPRequestHandler):
    def do_HEAD(self):
        self.send_response(200)
        self.send_header('Accept-Ranges','bytes')
        self.send_header('Content-Length',str(len(data)))
        self.send_header('ETag','"demo"')
        self.end_headers()

    def do_GET(self):
        start, end = map(int, self.headers['Range'][6:].split('-'))
        self.send_response(206)
        self.send_header('Content-Range',f'bytes {start}-{end}/{len(data)}')
        self.send_header('Content-Length',str(end-start+1))
        self.send_header('ETag','"demo"')
        self.end_headers()
        self.wfile.write(data[start:end+1])

def send(op, **args):
    b = json.dumps(dict(Op=op, **args)).encode()
    out = subprocess.check_output([root/'shim.exe','-console'], input=struct.pack('<I',len(b))+b,timeout=30)
    assert len(out)==4+struct.unpack('<I',out[:4])[0]
    res = json.loads(out[4:])
    assert res.get('OK'), res
    return res

with tempfile.TemporaryDirectory() as tmp, tempfile.TemporaryDirectory(dir=root if '--cross' in sys.argv else None) as dest, http.server.ThreadingHTTPServer(('127.0.0.1',0),Origin) as server:
    threading.Thread(target=server.serve_forever,daemon=True).start()
    d = pathlib.Path(tmp)
    (d/'stage').mkdir()
    sid = subprocess.check_output(['powershell','-NoProfile','[Security.Principal.WindowsIdentity]::GetCurrent().User.Value'],text=True).strip()
    config = d/'config.json'
    config.write_text(json.dumps(dict(staging_dir=str(d/'stage'),downloads_dir=dest,owner_sid=sid)))
    proc = subprocess.Popen([root/'daemon.exe','-config',config],stdout=subprocess.PIPE)
    try:
        assert b'ready' in proc.stdout.readline()
        send('list')
        ident = uuid.uuid4().hex
        send('prepare',ID=ident,Name='demo.bin',Source=dict(URL=f'http://127.0.0.1:{server.server_port}/demo',Scope='test'))
        send('commit',ID=ident)
        for _ in range(50):
            jobs=send('list')['Jobs']
            if jobs and jobs[0]['State']=='complete':
                break
            time.sleep(.2)
        assert (pathlib.Path(dest)/'demo.bin').read_bytes()==data, jobs
        assert not list(pathlib.Path(dest).glob('*.part'))
        assert not list((d/'stage').glob('*/data.part'))
        print('Console, shim, range transfer, history and publication passed')
    finally:
        proc.terminate()
        proc.wait()
        server.shutdown()
