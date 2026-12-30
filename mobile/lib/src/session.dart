import 'dart:convert';

import '../bridge.dart';
import 'api.dart';
import 'store.dart';

const _storageError = ApiException('无法访问设备安全存储，请解锁设备后重试');
const _changed = ApiException('会话已切换，请重新操作');
const _expired = '登录已过期，请重新登录';

/// One origin and one ticket per installation. Only these fields are durable.
/// Requests are concurrent, but storage writes must commit in session order.
class AppSession {
  AppSession(this._store, {required this.onSignedOut});

  final SessionStore _store;
  final void Function(String message) onSignedOut;

  ApiClient? _client;
  Ticket? _ticket;
  Json _state = const {};
  int _epoch = 0;
  int _refresh = 0;
  Future<void> _writes = Future.value();

  Json get state => _state;
  String? get address => _client?.origin.origin;
  bool get signedIn => _state['User'] != null;

  Future<void> _save() {
    final ticket = _ticket;
    final record = address == null
        ? null
        : jsonEncode({
            'origin': address,
            if (ticket != null) ...{
              'sid': ticket.value,
              'expires': ticket.expires,
            },
          });
    final operation = _writes.then((_) async {
      try {
        await _store.write(record);
      } catch (_) {
        // If replacement fails, try deleting the old credential. Never fall
        // back to a less secure store, even for a temporary login.
        try {
          await _store.write(null);
        } catch (_) {
          // The caller must still see the storage failure.
        }
        throw _storageError;
      }
    });
    _writes = operation.catchError((Object _) {});
    return operation;
  }

  Future<bool> restore() async {
    final String? raw;
    try {
      raw = await _store.read();
    } catch (_) {
      throw _storageError;
    }
    _ticket = null;
    _client = null;
    _state = const {};
    if (raw == null) return false;
    try {
      final record = jsonDecode(raw) as Json;
      final client = ApiClient(record['origin'] as String);
      if (record['sid'] != null) {
        final ticket = Ticket(
          client.origin,
          record['sid'] as String,
          record['expires'] as int,
        );
        if (ticket.validFor(client.origin)) _ticket = ticket;
      }
      _client = client;
    } catch (_) {
      _client = null;
      _ticket = null;
      await _save();
      return false;
    }
    await connect(address!);
    return true;
  }

  Future<void> connect(String input) async {
    final next = ApiClient(input);
    final epoch = ++_epoch;
    if (_ticket?.validFor(next.origin) != true) _ticket = null;
    _client = next;
    _state = const {};
    await _save();
    _check(epoch);
    await refresh();
  }

  void _check(int epoch) {
    if (_epoch != epoch) throw _changed;
  }

  Future<void> _signOut(String message) async {
    ++_epoch;
    _ticket = null;
    _state = Map.unmodifiable({
      'User': null,
      for (final field in ['Setup', 'Mode', 'Providers'])
        if (_state.containsKey(field)) field: _state[field],
    });
    final epoch = _epoch;
    final saving = _save();
    onSignedOut(message);
    try {
      await saving;
    } on ApiException catch (error) {
      if (_epoch == epoch) onSignedOut(error.message);
      rethrow;
    }
  }

  Future<void> _logout(ApiClient client) async {
    final ticket = _ticket;
    // Attempt revocation even if secure storage is temporarily unavailable.
    final clearing = _signOut('');
    final revoke = ticket != null && ticket.validFor(client.origin)
        ? client.post('logout', {}, ticket).then(
            (r) => r.data is Json && r.data['ok'] == true,
            onError: (Object _) => false,
          )
        : Future.value(true);
    await clearing;
    if (!await revoke) {
      throw const ApiException('已退出本机，服务器未确认会话撤销');
    }
  }

  Future<dynamic> api(String path, Json body) async {
    final client = _client;
    if (client == null) throw const ApiException('请先连接服务器');
    if (path == 'logout') {
      await _logout(client);
      return {'ok': true};
    }
    if (path == 'state') return refresh();
    final auth = authPaths.contains(path);
    if (auth && signedIn) throw const ApiException('请先退出当前账号');
    if (!auth && _ticket == null) throw const ApiException('请重新登录', 401);
    final epoch = _epoch;
    final reply = await _request(client, path, body, epoch);
    _check(epoch);
    if (auth) {
      if (reply.ticket == null ||
          reply.data is! Json ||
          reply.data['ok'] != true) {
        throw const ApiException('服务器没有返回有效的登录会话');
      }
      final loginEpoch = ++_epoch;
      _ticket = reply.ticket;
      try {
        await _save();
      } on ApiException {
        _check(loginEpoch);
        _ticket = null;
        rethrow;
      }
      _check(loginEpoch);
    } else if (path == 'password' && reply.data is Json && reply.data['ok'] == true) {
      await _signOut('密码已修改，请重新登录');
    }
    return reply.data;
  }

  Future<Reply> _request(
    ApiClient client,
    String path,
    Json body,
    int epoch,
  ) async {
    try {
      return await client.post(path, body, _ticket);
    } on ApiException catch (error) {
      _check(epoch);
      if (error.status == 401 && !authPaths.contains(path)) {
        await _signOut(_expired);
      }
      rethrow;
    }
  }

  Future<Json> refresh() async {
    final client = _client;
    if (client == null) throw const ApiException('请先连接服务器');
    final epoch = _epoch;
    final sequence = ++_refresh;
    final reply = await _request(client, 'state', {}, epoch);
    _check(epoch);
    if (_refresh != sequence) throw _changed;
    final data = reply.data;
    if (data is! Json ||
        data['Setup'] is! bool ||
        data['Mode'] is! String ||
        data['Providers'] is! List ||
        !data.containsKey('User')) {
      throw const ApiException('服务器状态格式不正确');
    }
    if (data['User'] == null) {
      _state = Map.unmodifiable({
        'Setup': data['Setup'],
        'Mode': data['Mode'],
        'Providers': data['Providers'],
        'User': null,
      });
      if (_ticket != null) await _signOut(_expired);
    } else {
      final user = data['User'];
      if (_ticket == null || user is! Json || user['ID'] is! int ||
          user['Disabled'] != false ||
          (signedIn && _state['User']['ID'] != user['ID'])) {
        await _signOut(_expired);
        throw const ApiException(_expired, 401);
      }
      _state = Map.unmodifiable(data);
    }
    return _state;
  }
}
