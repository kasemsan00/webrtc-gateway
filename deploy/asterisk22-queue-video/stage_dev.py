"""Stage dev-text 14131 settings into a private directory. Never edits live files."""
from pathlib import Path
import sys,re,subprocess,json
from difflib import unified_diff

def change(original,old,new,count=1):
    if original.count(old)!=count:
        raise RuntimeError("Unexpected " + old[:36])
    return original.replace(old,new)

def version(text,driver):
    if driver==15:
        text=change(text,'Playback(vrs-ivvr/waiting_short_1s)','Playback(vrs-ivvr/waiting_short_1s_timed22)\n same => n,Set(K2_QUEUE_VIDEO=1)')
    return change(text,'Set(K2_QUEUE_VIDEO=1)\n same => n,Queue(001,t,,,30)',
                  'Set(K2_QUEUE_VIDEO=1)\n same => n,Queue(001,t,,,40)')

def member(text):
    names = list(re.finditer(r"(?m)^\[001\][ \t]*$", text))
    if len(names) != 1:
        raise RuntimeError("Expected one 001 queue")
    start = names[0].end()
    end = text.find("\n[", start)
    if end < 0:
        end = len(text)
    section, changes = re.subn(r"(?m)^timeout=30$", "timeout=40", text[start:end])
    if changes != 1:
        raise RuntimeError("Expected one 30 second timeout in queue 001")
    return text[:start] + section + text[end:]

def pbx(text,driver):
    if driver==15:
        prefix='      - ./ippbx_ttrs_ivvr/asterisk18-chansip/'
        needle=prefix+'config:/etc/asterisk:ro\n'
        extra=(prefix+'modules/res_musiconhold_queue15.so:/usr/lib/asterisk/modules/res_musiconhold.so:ro\n'
               +prefix+'modules/format_h264wait.so:/usr/lib/asterisk/modules/format_h264wait.so:ro\n')
        return change(text,needle,needle+extra)
    needle='      - ./ippbx_ttrs_ivvr/asterisk22-app/modules/res_musiconhold_queue22.so:/usr/lib/asterisk/modules/res_musiconhold.so:ro\n'
    return change(text,needle,needle)

# Both dev-text services use host networking and advertise this local
# address in SDP. Asterisk asks getaddrinfo for its own hostname while
# creating channels. Only map it on the selected lab PBX, never on the host.
LAB_PBX_IP = "203.151.21.121"

def dev_pbx_hostname(text, driver):
    service = {15: "asterisk18-chansip", 22: "asterisk22-app"}[driver]
    pattern = r"(?m)^  " + re.escape(service) + r":[ \t]*$"
    headings = list(re.finditer(pattern, text))
    if len(headings) != 1:
        raise RuntimeError("Expected a single " + service + " service")
    start = headings[0].end()
    next_section = re.search(r"(?m)^(?:  )?[^ \t#\n]", text[start:])
    end = len(text) if not next_section else start + next_section.start()
    section = text[start:end]
    if re.search(r"(?m)^    extra_hosts\s*:", section):
        raise RuntimeError("Existing PBX extra_hosts requires review")
    original = "    hostname: asterisk-app\n    network_mode: host\n"
    replacement = original + '    extra_hosts:\n      - "asterisk-app=' + LAB_PBX_IP + '"\n'
    return text[:start] + change(section, original, replacement) + text[end:]

def verify_dev_hostname(before, after):
    assert before["hostname"] == "asterisk-app" and before["network_mode"] == "host"
    assert not before.get("extra_hosts")
    entry = after.pop("extra_hosts")
    assert entry in (["asterisk-app=" + LAB_PBX_IP], ["asterisk-app:" + LAB_PBX_IP],
                     {"asterisk-app": LAB_PBX_IP})
    if "extra_hosts" in before:
        after["extra_hosts"] = before["extra_hosts"]

def main():
    d=Path(sys.argv[1]).resolve()
    original=d/'base'
    staged=d/'staged'
    staged.mkdir(exist_ok=True,mode=0o700)
    for name,update in (
        ('dial15',lambda x:version(x,15)),('dial22',lambda x:version(x,22)),
        ('queue15',member),('queue22',member),
        ('generator22',lambda x:change(x,'out.append("timeout=30")','out.append("timeout=40")')),
        ('compose15',lambda x:dev_pbx_hostname(pbx(x,15),15)),
        ('compose22',lambda x:dev_pbx_hostname(pbx(x,22),22))):
        raw=(original/name).read_bytes()
        eol='\r\n' if b'\r\n' in raw else '\n'
        old=raw.decode('utf8').replace('\r\n','\n')
        new=update(old)
        (staged/name).write_bytes(new.replace('\n',eol).encode('utf8'))
        diff=list(unified_diff(old.splitlines(),new.splitlines(),n=0))
        print(name,'changes',len(diff)-3)
    compile((staged/'generator22').read_text(),'generator22','exec')
    def merged(root,files):
        args=['docker','compose','--project-directory',str(root)]
        for f in files:
            args.extend(['-f',str(f)])
        return json.loads(subprocess.check_output(args+['config','--format','json'],cwd=root))
    for name,service in [('compose15','asterisk18-chansip'),('compose22','asterisk22-app')]:
        root=Path('/data/new_ippbx_ttrs_ivvr')
        files=[]
        old=merged(root,files+[original/name])
        new=merged(root,files+[staged/name])
        a,b=old['services'][service],new['services'][service]
        extra=[m for m in b['volumes'] if m not in a['volumes']]
        assert len(extra)=={'compose22':0,'compose15':2}[name]
        for mount in extra:
            assert mount['type']=='bind'
            assert mount.get('read_only')
            b['volumes'].remove(mount)
        verify_dev_hostname(a,b)
        assert old==new,service
        print(service,'no unrelated changes')

if __name__=='__main__':
    main()
