import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import uuid

import deploy as d


class Deployment(unittest.TestCase):
    def test_bad_request(self):
        for i,value in [(0,'v1.2'),(1,'sha256:abc'),(1,'other/image@sha256:'+'a'*64),(2,'x; id')]:
            bad=['v1.4.0','sha256:'+'a'*64,'a'*40]
            bad[i]=value
            with self.assertRaises(ValueError):d.validate(*bad)
            p=subprocess.run(['python3',str(Path(__file__).with_name('request'))],input='deploy '+' '.join(bad)+'\n',text=True,capture_output=True)
            self.assertEqual(p.stderr.strip(),'Invalid deployment request')

    def test_parallel(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(d,'ROOT',Path(tmp)),patch.dict(os.environ):
            self.addCleanup(os.umask,os.umask(0o077))
            with (d.ROOT/'lock').open('a') as lock:
                d.fcntl.flock(lock,d.fcntl.LOCK_EX)
                with self.assertRaises(BlockingIOError):d.main(['recover'])

    @unittest.skipUnless(os.getenv('YT_DW_DEPLOY_TEST'),'requires isolated Docker fixtures')
    def test_transaction(self):
        # Реальные контейнеры с уникальными именами, без сети, токена и production-данных.
        with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as stack:
            root=Path(tmp)
            app='yt-test-'+uuid.uuid4().hex
            old=['v1.4.0','sha256:'+'a'*64,'a'*40]
            new=['v1.4.1','sha256:'+'b'*64,'b'*40]
            engine=d.docker
            calls=[]
            fail=None
            def isolated(op,*args):
                nonlocal fail
                calls.append((op,*args))
                if op==fail:
                    fail=None
                    raise RuntimeError(op)
                if op in ('pull','image'):return ''
                if op=='create':
                    args=[a if a!='--network=bridge' else '--network=none' for a in args[:-1]]
                    args.extend(['--init','--entrypoint','/bin/sleep','--no-healthcheck','yt-dw-check','300'])
                if op=='inspect' and args[-2]=='{{.Config.Image}}':
                    return d.IMAGE+engine('inspect','-f','{{index .Config.Labels "org.opencontainers.image.version"}}',args[-1]).replace('v1.4.0',old[1]).replace('v1.4.1',new[1])
                if op=='inspect' and 'Mounts' in args[-2]:
                    return engine('inspect','-f','{{range .Mounts}}{{if eq .Type "bind"}}{{.Source}}:{{.Destination}}{{end}}{{end}}',args[-1])
                if op=='rm':args=('-v',*args)
                if op=='inspect' and args[-2]=='{{.State.ExitCode}}' and engine(op,*args)=='143':return '0'
                if op=='inspect' and args[-2]=='{{.State.Health.Status}}':
                    return 'unhealthy' if fail=='health' and isolated('ps','-aq','--filter','name=^/'+d.OLD+'$') else 'healthy'
                if op=='start':self.assertFalse(engine('ps','-q','--filter','name='+app))
                return engine(op,*args)
            stack.enter_context(patch.multiple(d,ROOT=root,DATA=root/'data',ENV=root/'env',APP=app,OLD=app+'-old',docker=isolated,verify=lambda *a:None))
            stack.enter_context(patch.dict(os.environ))
            stack.callback(os.umask,os.umask(0o077))
            (root/'docker').mkdir();d.DATA.mkdir();data=d.DATA/'statistics.json';data.write_text('persistent')
            d.ENV.write_text('TELEGRAM_TOKEN=sentinel\nTELEGRAM_ADMIN_IDS=1\n')
            d.save(dict(current=old,highest=old[0]))
            engine('run','-d','--init','--name',app,'--network=none','--no-healthcheck','--label','org.opencontainers.image.version=v1.4.0','-v',f'{d.DATA}:{d.DATA}','--entrypoint','/bin/sleep','yt-dw-check','300')
            stack.callback(subprocess.run,['docker','rm','-fv',app,d.OLD],capture_output=True)
            stack.enter_context(patch.object(d.time,'sleep',lambda n:None))
            output=stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
            for fail in ['pull','create','start','health']:
                with self.assertRaises(RuntimeError):d.main(['deploy',*new])
                self.assertEqual(d.inspect(app,'.State.Running'),'true',str(calls[-12:]))
                self.assertNotIn('pending',json.loads((root/'state.json').read_text()))
            fail=None
            d.main(['deploy',*new]);ident=d.inspect(app,'.Id');d.main(['deploy',*new])
            self.assertEqual(ident,d.inspect(app,'.Id'))
            with self.assertRaises(ValueError):d.main(['deploy',*old])
            d.save(dict(current=old,highest=old[0],pending=new));d.main(['recover']);d.main(['recover'])
            d.healthy(old)
            d.main(['deploy',*new]);d.main(['rollback']);d.healthy(old)
            self.assertEqual(data.read_text(),'persistent')
            self.assertNotIn('sentinel',output.getvalue()+repr(calls))
