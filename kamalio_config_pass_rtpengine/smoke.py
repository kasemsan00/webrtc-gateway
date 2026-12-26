"""Run inside an isolated Kamailio container. Fixture simulates successful auth and lookup."""
import socket, subprocess, time
from pathlib import Path
import sys
root=Path('cfg/k2')
chan='--chan' in sys.argv
private='--private' in sys.argv
settings=(root/'settings.cfg').read_text()
settings=settings.replace('K2_PBX "127.0.0.1"', 'K2_PBX "127.0.0.2"').replace('K2_AMEDIA "PUBLIC_IP"', 'K2_AMEDIA "192.0.2.2"')
if private:
    settings=settings.replace('K2_PRIVATE_PORT 0','K2_PRIVATE_PORT 5098')
Path('/tmp/k2.cfg').write_text('''#!KAMAILIO
#!substdef "!PUBLIC_IP!127.0.0.1!g"
#!substdef "!ASTERISK_TARGET!127.0.0.2:5160!g"
#!substdef "!ASTERISK_PORT!5160!g"
#!substdef "!SIP_PORT!5098!g"
listen=tcp:127.0.0.1:5098
listen=udp:0.0.0.0:5098
children=1
tcp_children=1
loadmodule "pv.so"
loadmodule "kex.so"
loadmodule "sl.so"
loadmodule "textops.so"
loadmodule "siputils.so"
loadmodule "xlog.so"
loadmodule "htable.so"
loadmodule "nathelper.so"
modparam("sl","bind_tm",0)
modparam("nathelper","received_avp","$avp(received)")
'''+('#!define K2_PBX_UDP\n' if '--override' in sys.argv else '')+settings+(root/'routes.cfg').read_text()+'''
request_route {
    if ($hdr(X-Fixture) != "anonymous") $avp(k2auth) = $fU;
    if (is_method("REGISTER")) {
        route(K2_REG);
        route(K2_SAVED);
        if (isbflagset(12)) sl_send_reply("200","Registered");
        else sl_send_reply("200","Legacy");
        exit;
    }
    if ($hdr(X-Fixture) == "inbound") {
        $avp(astrr)="yes";
        setbflag(12);
        $du="sip:127.0.0.1:" + $hdr(X-Port) + ";transport=tcp";
    } else if ($hdr(X-Fixture) != "no-pbx") {
        $avp(to_ast22)="1";
        if ($hdr(X-Fixture) == "bare") $du="sip:ASTERISK_TARGET";
        else if ($hdr(X-Fixture) == "other-route") $du="sip:ASTERISK_TARGET;transport=tcp";
        else if ($hdr(X-Fixture) != "unknown") $du="sip:ASTERISK_TARGET;transport='''+('udp' if chan and '--override' not in sys.argv else 'tcp')+'''";
    }
    if ($hdr(X-Fixture) == "queue-video") $avp(qvideo) = "1";
    if ($hdr(X-Fixture) == "queue-agent") $avp(qagent) = "1";
    route(K2_TO_PBX);
    if ($hdr(X-Fixture) == "bare" && ($du != "sip:ASTERISK_TARGET;transport=udp" || $avp(k2legacy) != "1")) {
        sl_send_reply("500","Wrong transport");
        exit;
    }
    route(K2_BRANCH);
    if (has_totag() && $hdr(X-Fixture) == "inbound" && $avp(k2topeer) == "AVP") sl_send_reply("200","Pinned");
    else if (isbflagset(13)) sl_send_reply("200","Direct");
    else sl_send_reply("200","Relay");
}
''')
p=subprocess.Popen(['kamailio','-DD','-E','-f','/tmp/k2.cfg'])
seq=0
def connect(ip='127.0.0.1'):
    if chan and ip=='127.0.0.2':
        sock=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
        sock.settimeout(2)
        sock.bind((ip,5160))
        sock.connect(('127.0.0.1',5098))
        return sock
    return socket.create_connection(('127.0.0.1',5098),2,(ip,0))
def send(s,expect,user='new405',reg=False,mode='ok',port=20000,tag='',expires=120,cid='check',video=20002,ua='WebRTC-SIP-Gateway',change=None,policy='auto',profile=None,domain='lab.invalid',number='9999'):
    global seq
    seq+=1
    method='REGISTER' if reg else 'INVITE'
    a,b=s.getsockname()
    body='' if reg else f'v=0\r\no=- 1 1 IN IP4 {a}\r\ns=test\r\nc=IN IP4 {a}\r\nt=0 0\r\nm=audio {port} RTP/AVPF 111\r\na=rtpmap:111 opus/48000/2\r\na=rtcp-mux\r\nm=video {video} RTP/AVPF 96\r\na=rtpmap:96 H264/90000\r\na=rtcp-mux\r\n'
    if mode=='inbound': body=body.replace('c=IN IP4 127.0.0.2','c=IN IP4 192.0.2.2')
    if chan: body=body.replace('RTP/AVPF','RTP/AVP')
    if change: body=body.replace(*change)
    target='lab.invalid' if reg else ('new405@127.0.0.1:5090' if mode=='inbound' else number+'@lab.invalid')
    msg=f"""{method} sip:{target} SIP/2.0
Via: SIP/2.0/TCP {a}:{b};branch=z9hG4bK{seq}
From: <sip:{user}@lab.invalid>;tag=first
To: <sip:{user}@lab.invalid>{tag}
Call-ID: {cid}
CSeq: {seq} {method}
Contact: <sip:{user}@{a}:5090>
User-Agent: {ua}{'-Trunk' if reg else ''}/1
Expires: {expires}
X-Fixture: {mode}
X-K2-Media-Route: {policy}
X-K2-Policy-Version: 4
X-Port: {gw.getsockname()[1]}
Content-Type: application/sdp
Content-Length: {len(body)}

"""
    if chan and mode=='inbound': msg=msg.replace('SIP/2.0/TCP','SIP/2.0/UDP')
    if policy is None:
        msg=msg.replace('X-K2-Media-Route: None\nX-K2-Policy-Version: 4\n','')
    if profile is not None:
        msg=msg.replace('X-Fixture:', 'X-K2-RTP-Profile: '+profile+'\nX-Fixture:')
    msg=msg.replace('lab.invalid',domain)
    s.sendall((msg.replace('\n','\r\n')+body).encode())
    data=b''
    while b'\r\n\r\n' not in data:
        block=s.recv(8192)
        assert block
        data+=block
    line=data.split(b'\r\n')[0].decode()
    print(seq,line,flush=True)
    if chan and mode=='inbound': s.close()
    assert line=='SIP/2.0 200 '+expect,line
try:
    time.sleep(1)
    gw=connect()
    send(gw,'Relay')
    remote=connect('127.0.0.3')
    prof='AVP' if chan else 'AVPF'
    send(remote,'Registered' if private else 'Legacy',user='remote',reg=True,profile=prof)
    send(remote,'Direct' if private else 'Relay',user='remote',cid='remote',profile=prof)
    send(gw,'Registered',reg=True,profile=prof)
    send(gw,'Registered',user='second_user',reg=True,profile=prof)
    send(gw,'Direct',user='second_user',profile=prof,cid='second-auto')
    send(gw,'Relay',user='second_user',profile=prof,policy='relay',cid='second-relay')
    if '--override' not in sys.argv:
        send(gw,'Direct',profile=prof,mode='unknown',cid='unknown')
    if chan:
        send(gw,'Direct',profile=prof,mode='bare',cid='udp-default')
        if '--override' not in sys.argv:
            send(gw,'Direct',profile=prof,mode='other-route',cid='tcp-mismatch')
    send(gw,'Relay',policy='inherit',profile=prof)
    send(gw,'Relay',profile=prof,domain='other.invalid')
    send(gw,'Relay',profile=prof,mode='anonymous',cid='not-auth')
    send(gw,'Relay',profile=prof,ua='Ordinary-Phone',cid='wrong-ua')
    send(gw,'Relay',profile=prof,policy=None,cid='standard-phone')
    send(gw,'Direct',profile=prof,change=('127.0.0.1','192.0.2.65'),cid='other-media')
    send(gw,'Direct',profile=prof,change=('a=rtcp-mux','a=inactive'),cid='no-mux')
    send(connect('127.0.0.2'),'Relay',mode='inbound',port=10000,video=10002,cid='wrong-domain',domain='other.invalid')
    send(gw,'Registered',reg=True,profile=prof,domain='127.0.0.1')
    send(connect('127.0.0.2'),'Direct',mode='inbound',port=10000,video=10002,cid='pbx-alias',domain='127.0.0.2')
    send(gw,'Direct',profile=prof,cid='another-number',number='65887')
    send(gw,'Relay',profile=prof,cid='no-pbx-flag',number='65887',mode='no-pbx')
    send(gw,'Direct',profile=prof,mode='queue-agent',cid='queue-translation')
    send(gw,'Direct',profile=prof,cid='verified')
    send(connect('127.0.0.2'),'Direct',mode='inbound',port=10000,video=10002,cid='loopback',change=('192.0.2.2','127.0.0.1'))
    send(gw,'Legacy',reg=True,policy=None)
    send(gw,'Relay',profile=prof)
    send(gw,'Legacy',reg=True,mode='anonymous')
    if chan:
        send(gw,'Registered',reg=True)
        send(gw,'Direct')
        send(gw,'Registered',reg=True,profile='AVP')
        send(gw,'Direct',profile='AVP')
        send(gw,'Direct',profile='AVPF')
        send(gw,'Direct',profile='AVP',mode='queue-video')
        send(gw,'Relay',profile='AVP',policy='relay')
        send(gw,'Direct',profile='AVP',video=40000)
        send(gw,'Direct',profile='AVP',change=('H264','VP8'))
        send(gw,'Registered',reg=True,profile='AVPF')
        send(connect('127.0.0.2'),'Direct',mode='inbound',port=10000,video=10002,cid='wrong')
        send(gw,'Registered',reg=True,expires=0,profile='AVP')
    else:
        send(gw,'Registered',reg=True)
        send(gw,'Direct')
        for change in [('RTP/AVPF','RTP/AVP'),('a=rtcp-mux','a=ice-ufrag:abc'),('127.0.0.1','10.0.0.5'),('H264','VP8'),('opus','unknown'),('a=rtpmap:96 H264/90000','a=rtpmap:96 H264/90000\\r\\na=ice-ufrag:abc')]:
            send(gw,'Direct',change=change)
        send(gw,'Relay',user='other')
        send(gw,'Direct',video=40000)
        send(gw,'Relay',mode='anonymous')
        send(connect(),'Relay')
        send(connect('127.0.0.2'),'Direct',mode='inbound',port=10000,video=10002,cid='incoming')
        send(gw,'Registered',user='different8',reg=True)
        send(gw,'Direct',user='different8',cid='other')
        send(gw,'Legacy',reg=True,user='normal',ua='Phone')
        send(gw,'Relay',user='normal')
        send(gw,'Registered',reg=True,expires=0)
        send(gw,'Relay',cid='unregistered')
        send(gw,'Registered',reg=True)
        send(gw,'Relay',policy='relay')
        send(gw,'Relay',policy='invalid')
        send(gw,'Registered',reg=True,policy='relay')
        send(connect('127.0.0.2'),'Relay',mode='inbound',port=10000,video=10002,cid='incoming2')
        send(gw,'Registered',reg=True)
        send(gw,'Direct',port=20050)
        send(gw,'Direct',port=20051)
        send(gw,'Legacy',reg=True,policy=None)
        send(gw,'Relay',policy=None)
        send(gw,'Relay',profile='AVPF')
        send(connect('127.0.0.2'),'Relay',mode='inbound',port=10000,video=10002,cid='standard')
        send(gw,'Registered',reg=True,profile='AVPF')
        send(gw,'Relay',policy=None)
        send(gw,'Direct',profile='AVPF')
        send(gw,'Direct',profile='AVPF',mode='queue-video',cid='queue-video')
        send(gw,'Direct',profile='AVPF',mode='queue-agent',cid='queue-agent')
        send(gw,'Direct',profile='AVPF',cid='ordinary')
        send(gw,'Direct',profile='AVP')
        send(gw,'Direct',profile='mixed')
        send(gw,'Direct',profile='AVPF\nX-K2-RTP-Profile: AVPF')
        send(gw,'Direct') # media profile is independent of route policy
        for change in [('96 H264/90000','99 H264/90000'),('RTP/AVPF 96','RTP/AVP 96'),('H264/90000\r\na=rtcp-mux','H264/90000'),('a=rtpmap:96','c=IN IP4 127.0.0.6\r\na=rtpmap:96')]:
            send(gw,'Direct',profile='AVPF',change=change)
        send(gw,'Registered',reg=True,policy='relay',profile='AVPF')
        send(gw,'Relay',profile='AVPF')
        send(gw,'Registered',reg=True)
        send(gw,'Registered',reg=True,profile='AVP',policy='relay')
        send(connect('127.0.0.2'),'Relay',mode='inbound',port=10000,video=10002,cid='relayed')
        send(gw,'Registered',reg=True,profile='AVPF')
        send(connect('127.0.0.2'),'Pinned',mode='inbound',port=10000,video=10002,cid='relayed',tag=';tag=second')
        send(gw,'Registered',reg=True)
        send(gw,'Relay',policy='relay',cid='fresh')
        send(gw,'Direct',tag=';tag=second')
        send(gw,'Registered',reg=True,expires=0)
finally:
    p.terminate()
    p.wait(timeout=5)
