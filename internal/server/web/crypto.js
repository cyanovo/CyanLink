/* CyanLink 浏览器端密码学原语：SHA-256 / HMAC / PBKDF2。
 * 之所以不用 WebCrypto：面板走 http:// 明文（IP 直连），不是安全上下文，
 * window.crypto.subtle 在非安全上下文不可用。这里用纯 JS 实现，纯函数、无依赖。
 * 与 Go 端 internal/auth 的 PBKDF2/HMAC 必须逐字节一致（有跨语言对照测试）。
 */
(function (root, factory) {
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  } else {
    root.CyanCrypto = api;
  }
})(typeof self !== 'undefined' ? self : this, function () {
  'use strict';

  var K = [
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
  ];

  function rotr(x, n) { return (x >>> n) | (x << (32 - n)); }

  function concat(a, b) {
    var out = new Uint8Array(a.length + b.length);
    out.set(a, 0);
    out.set(b, a.length);
    return out;
  }

  function utf8(str) {
    if (typeof TextEncoder !== 'undefined') return new TextEncoder().encode(str);
    var s = unescape(encodeURIComponent(str));
    var out = new Uint8Array(s.length);
    for (var i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
    return out;
  }

  function sha256(bytes) {
    var l = bytes.length;
    var padLen = ((l + 9 + 63) >> 6) << 6;
    var padded = new Uint8Array(padLen);
    padded.set(bytes);
    padded[l] = 0x80;
    var dv = new DataView(padded.buffer);
    var bitsHi = Math.floor(l / 536870912); // l*8 的高 32 位
    var bitsLo = (l * 8) % 4294967296;
    dv.setUint32(padLen - 8, bitsHi);
    dv.setUint32(padLen - 4, bitsLo);

    var H = [0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19];
    var w = new Uint32Array(64);
    for (var off = 0; off < padLen; off += 64) {
      for (var i = 0; i < 16; i++) w[i] = dv.getUint32(off + i * 4);
      for (i = 16; i < 64; i++) {
        var s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
        var s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
        w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
      }
      var a = H[0], b = H[1], c = H[2], d = H[3], e = H[4], f = H[5], g = H[6], h = H[7];
      for (i = 0; i < 64; i++) {
        var S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
        var ch = (e & f) ^ (~e & g);
        var t1 = (h + S1 + ch + K[i] + w[i]) >>> 0;
        var S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
        var maj = (a & b) ^ (a & c) ^ (b & c);
        var t2 = (S0 + maj) >>> 0;
        h = g; g = f; f = e; e = (d + t1) >>> 0;
        d = c; c = b; b = a; a = (t1 + t2) >>> 0;
      }
      H[0] = (H[0] + a) >>> 0; H[1] = (H[1] + b) >>> 0; H[2] = (H[2] + c) >>> 0; H[3] = (H[3] + d) >>> 0;
      H[4] = (H[4] + e) >>> 0; H[5] = (H[5] + f) >>> 0; H[6] = (H[6] + g) >>> 0; H[7] = (H[7] + h) >>> 0;
    }
    var out = new Uint8Array(32);
    var odv = new DataView(out.buffer);
    for (i = 0; i < 8; i++) odv.setUint32(i * 4, H[i]);
    return out;
  }

  function hmacSha256(key, msg) {
    var block = 64;
    if (key.length > block) key = sha256(key);
    var k = new Uint8Array(block);
    k.set(key);
    var ipad = new Uint8Array(block);
    var opad = new Uint8Array(block);
    for (var i = 0; i < block; i++) {
      ipad[i] = k[i] ^ 0x36;
      opad[i] = k[i] ^ 0x5c;
    }
    return sha256(concat(opad, sha256(concat(ipad, msg))));
  }

  function pbkdf2(password, salt, iter, keyLen) {
    var out = new Uint8Array(keyLen);
    var offset = 0;
    var blockIdx = 1;
    while (offset < keyLen) {
      var cnt = new Uint8Array([(blockIdx >>> 24) & 255, (blockIdx >>> 16) & 255, (blockIdx >>> 8) & 255, blockIdx & 255]);
      var u = hmacSha256(password, concat(salt, cnt));
      var t = new Uint8Array(u.length);
      t.set(u);
      for (var i = 1; i < iter; i++) {
        u = hmacSha256(password, u);
        for (var j = 0; j < t.length; j++) t[j] ^= u[j];
      }
      var take = Math.min(t.length, keyLen - offset);
      out.set(t.subarray(0, take), offset);
      offset += take;
      blockIdx++;
    }
    return out;
  }

  function bytesToHex(bytes) {
    var s = '';
    for (var i = 0; i < bytes.length; i++) {
      var h = bytes[i].toString(16);
      s += h.length === 1 ? '0' + h : h;
    }
    return s;
  }

  function hexToBytes(hex) {
    if (hex.length % 2 !== 0) throw new Error('hex 长度必须为偶数');
    var out = new Uint8Array(hex.length / 2);
    for (var i = 0; i < out.length; i++) {
      out[i] = parseInt(hex.substr(i * 2, 2), 16);
    }
    return out;
  }

  function randomHex(nBytes) {
    var b = new Uint8Array(nBytes);
    if (typeof crypto !== 'undefined' && crypto.getRandomValues) {
      crypto.getRandomValues(b);
    } else {
      for (var i = 0; i < b.length; i++) b[i] = Math.floor(Math.random() * 256);
    }
    return bytesToHex(b);
  }

  // 密码 -> 32 字节 verifier（与服务端 auth.Verifier 一致）
  function deriveVerifier(password, saltHex, iter) {
    return bytesToHex(pbkdf2(utf8(password), hexToBytes(saltHex), iter, 32));
  }

  // 用 verifier 对 nonce 做 HMAC-SHA256（与服务端 auth.Proof 一致）
  function prove(verifierHex, nonce) {
    return bytesToHex(hmacSha256(hexToBytes(verifierHex), utf8(nonce)));
  }

  return {
    sha256Hex: function (str) { return bytesToHex(sha256(utf8(str))); },
    sha256Bytes: sha256,
    hmacSha256: hmacSha256,
    pbkdf2: pbkdf2,
    deriveVerifier: deriveVerifier,
    prove: prove,
    randomHex: randomHex,
    bytesToHex: bytesToHex,
    hexToBytes: hexToBytes,
    utf8: utf8
  };
});
