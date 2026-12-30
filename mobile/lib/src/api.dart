import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data' show BytesBuilder;

import 'package:flutter/foundation.dart' show kDebugMode;

import '../bridge.dart';

const authPaths = {'setup', 'register', 'login'};
const _invalidOrigin = ApiException(
  kDebugMode
      ? '请输入完整 HTTPS 地址，开发调试也可用 http://127.0.0.1:端口'
      : '请输入完整 HTTPS 地址，不含路径、账号或参数',
);

/// Accept only an authority. Validate before Uri can normalize slashes,
/// credentials, escaped characters or alternative spellings of loopback.
Uri parseOrigin(String input) {
  final source = input.trim();
  final match = RegExp(
    r'^(https?)://(\[[0-9a-fA-F:]+\]|[a-zA-Z0-9.-]+)(?::([0-9]{1,5}))?/?$',
    caseSensitive: false,
  ).firstMatch(source);
  if (match == null) throw _invalidOrigin;
  final host = match[2]!;
  final port = int.tryParse(match[3] ?? '');
  if (port != null && (port < 1 || port > 65535)) throw _invalidOrigin;
  if (!host.startsWith('[')) {
    final label = RegExp(r'^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$');
    if (host.length > 253 || !host.split('.').every(label.hasMatch)) {
      throw _invalidOrigin;
    }
  }
  final uri = Uri.tryParse(source);
  if (uri == null ||
      !(uri.scheme == 'https' ||
          (kDebugMode && uri.scheme == 'http' && host == '127.0.0.1'))) {
    throw _invalidOrigin;
  }
  return Uri.parse(uri.origin);
}

class Ticket {
  Ticket(this.origin, this.value, this.expires);

  final Uri origin;
  final String value;
  final int expires;

  bool validFor(Uri target) =>
      origin == target &&
      RegExp(r'^[A-Za-z0-9_-]{1,128}$').hasMatch(value) &&
      expires > DateTime.now().millisecondsSinceEpoch;

  static Ticket? fromHeaders(Uri origin, HttpHeaders headers) {
    for (final raw in headers[HttpHeaders.setCookieHeader] ?? const <String>[]) {
      if (!raw.startsWith('sui_sid=')) continue;
      final cookie = Cookie.fromSetCookieValue(raw);
      final age = cookie.maxAge ?? 0;
      if (age <= 0 ||
          cookie.domain != null ||
          cookie.path != '/' ||
          !cookie.httpOnly ||
          cookie.secure != (origin.scheme == 'https')) {
        return null;
      }
      final expires = DateTime.now()
          .add(Duration(seconds: age.clamp(0, 43200)))
          .millisecondsSinceEpoch;
      final ticket = Ticket(origin, cookie.value, expires);
      return ticket.validFor(origin) ? ticket : null;
    }
    return null;
  }
}

typedef Reply = ({dynamic data, Ticket? ticket});

class ApiClient {
  ApiClient(String address) : origin = parseOrigin(address);

  final Uri origin;

  Future<Reply> post(String path, Json body, [Ticket? ticket]) async {
    if (!RegExp(r'^[a-z]+(/[a-z]+)?$').hasMatch(path)) {
      throw const ApiException('接口路径无效');
    }
    if (ticket != null && !ticket.validFor(origin)) {
      throw const ApiException('请重新登录', 401);
    }
    // A separate client lets timeout close the socket even during a long
    // poll. Never retry a write or follow a server redirect.
    final client = HttpClient()..connectionTimeout = const Duration(seconds: 8);
    if (origin.host == '127.0.0.1') client.findProxy = (_) => 'DIRECT';
    try {
      return await _send(client, path, body, ticket).timeout(
        Duration(seconds: path == 'logout' ? 5 : 25),
      );
    } on ApiException {
      rethrow;
    } on TimeoutException {
      throw const ApiException('连接超时，请检查网络和服务器状态');
    } on HandshakeException {
      throw const ApiException('无法验证 HTTPS 连接，请检查证书和地址');
    } on IOException {
      throw const ApiException('无法连接服务器，请检查地址和网络');
    } catch (_) {
      throw const ApiException('请求或服务器响应格式不正确');
    } finally {
      client.close(force: true);
    }
  }

  Future<Reply> _send(
    HttpClient client,
    String path,
    Json body,
    Ticket? ticket,
  ) async {
    final bytes = utf8.encode(jsonEncode(body));
    if (bytes.length > 32768) {
      throw const ApiException('请求超过 32768 字节，请缩短内容', 413);
    }
    final request = await client.postUrl(origin.resolve('/api/$path'));
    request
      ..followRedirects = false
      ..contentLength = bytes.length;
    request.headers
      ..set(HttpHeaders.contentTypeHeader, 'application/json')
      ..set('X-Assistant', 'settings-v1')
      ..set('Origin', origin.origin)
      ..set(HttpHeaders.hostHeader, origin.authority);
    if (ticket != null) request.cookies.add(Cookie('sui_sid', ticket.value));
    request.add(bytes);
    final response = await request.close();
    if (response.statusCode != 200) {
      throw _failure(response.statusCode, path);
    }
    if (response.headers.contentType?.mimeType != 'application/json') {
      throw const ApiException('服务器未返回 JSON，请检查地址');
    }
    // Up to 50 turns, including escaped JSON text. Limit decompressed bytes.
    final buffer = BytesBuilder(copy: false);
    await for (final chunk in response) {
      if (buffer.length + chunk.length > 24 * 1024 * 1024) {
        throw const ApiException('服务器响应过大');
      }
      buffer.add(chunk);
    }
    final data = jsonDecode(utf8.decode(buffer.takeBytes()));
    if (data is! Json && data is! List) {
      throw const ApiException('服务器响应格式不正确');
    }
    return (
      data: data,
      ticket: authPaths.contains(path)
          ? Ticket.fromHeaders(origin, response.headers)
          : null,
    );
  }

  // Even a reverse proxy may return arbitrary text containing a submitted
  // value. Map by operation and status instead of exposing response bodies.
  ApiException _failure(int status, String path) {
    final message = switch (status) {
      >= 300 && < 400 => '已拒绝服务器重定向，请填写最终地址',
      400 => '请求内容不符合要求，请检查填写的字段',
      401 when path == 'login' => '账号或密码不正确，或账号已停用',
      401 => '登录已过期，请重新登录',
      403 when path == 'register' => '注册未开放或邀请码无效',
      403 when path == 'setup' => '请核对初始化码和服务器地址',
      403 when path == 'password' => '请核对原密码',
      403 => '请求被拒绝，请检查权限和服务器地址',
      404 => '未找到相应记录或接口',
      409 when path == 'register' => '用户名已被注册',
      409 when path == 'profiles/save' => '连接名称已被使用',
      409 => '操作冲突，请刷新后确认当前状态',
      413 => '请求过大，请缩短内容',
      429 => '请求过于频繁，请稍后再试',
      502 => '无法获取上游响应，请检查连接配置',
      _ => '服务器暂时无法处理请求，请稍后再试',
    };
    return ApiException(message, status);
  }
}
