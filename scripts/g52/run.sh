#!/usr/bin/env bash
# Run in a disposable lab working directory containing load.py, etc/ and g52.test.
set -euo pipefail
: "${ASTERISK_IMAGE:?Asterisk 22 image required}"
: "${RTPENGINE_IMAGE:?RTPengine userspace image required}"
[[ -x ./g52.test && -f etc/pjsip.conf && -f load.py ]]
a="echo-g52-$$"
r="relay-g52-$$"
echo_id=
relay_id=
cleanup() {
  if [[ -n "$relay_id" ]]; then docker rm -f "$relay_id" >/dev/null; fi
  if [[ -n "$echo_id" ]]; then docker rm -f "$echo_id" >/dev/null; fi
}
trap cleanup EXIT
export G52_PBX="$a" G52_RELAY="$r"
echo_id=$(docker run --pull never --network none --name "$a" --cpus 2 --memory 768m --pids-limit 512 -d -v "$PWD/etc:/etc/asterisk:ro" --entrypoint /usr/sbin/asterisk "$ASTERISK_IMAGE" -f -g -vv)
relay_id=$(docker run --pull never --network "container:$a" --name "$r" --cpus 2 --memory 512m --pids-limit 180 -d --entrypoint /usr/bin/rtpengine "$RTPENGINE_IMAGE" --config-file=none --foreground --log-stderr --interface=127.0.0.1 --listen-ng=127.0.0.1:2223 --port-min=30000 --port-max=34000 --table=-1 --num-threads=4)
ffmpeg -v error -n -f lavfi -i testsrc2=size=1280x720:rate=30 -frames:v 30 -c:v libx264 -profile:v baseline -preset veryfast -tune zerolatency -threads 2 -b:v 1500k -x264-params 'aud=1:keyint=30:scenecut=0:slice-max-size=1100' -f h264 test.264
sleep 3
pid=$(docker inspect -f '{{.State.Pid}}' "$a")
lab() {
  docker exec "$a" asterisk -rx 'core show channels count' | grep '^0 active channels'
  nsenter -t "$pid" -n nice -n 8 python3 load.py "$@"
  sleep 2
}
for condition in clean loss1 loss3 loss5 delay jitter mixed; do
  for route in direct relay; do
    lab 1 "$route" 12 "$condition" | tee -a impair.log
    nice -n 10 ffmpeg -nostdin -hide_banner -threads 1 -r 30 -i direct-clean.264 -threads 1 -r 30 -i "$route-$condition.264" -filter_complex_threads 1 -lavfi ssim -f null - 2>&1 | grep 'SSIM Y:' | sed "s/^.*SSIM/$route-$condition.264 SSIM/" >>ssim.log
  done
done
for n in 10 25 50 100; do
  for route in direct relay; do
    lab "$n" "$route" 12 clean | tee -a load.log
    lab "$n" "$route" 12 webrtc | tee -a final.log
  done
done

