FROM debian:bookworm-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends build-essential autoconf ca-certificates file libedit-dev libjansson-dev libncurses-dev libxml2-dev libsqlite3-dev libssl-dev uuid-dev pkg-config libcurl4-openssl-dev liburiparser-dev libogg-dev libopus-dev libsrtp2-dev libspeex-dev libspeexdsp-dev libvorbis-dev libspandsp-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /build
COPY ast.tar.gz /
RUN echo "0953564c44fa49827f3c9d70ca6e80db83828c9848440852c6be44c961855353  /ast.tar.gz" | sha256sum -c - && tar -xzf /ast.tar.gz --strip-components=1 && ./configure --without-pjproject --with-jansson && make menuselect.makeopts && menuselect/menuselect --disable BUILD_NATIVE --disable-all --enable res_musiconhold --enable format_h264 menuselect.makeopts && make -j3 res formats && cat include/asterisk/buildopts.h | head -15 && test -s res/res_musiconhold.so
