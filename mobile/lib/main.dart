import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'bridge.dart';
import 'screens/auth_screen.dart';
import 'screens/jobs_screen.dart';
import 'screens/library_screen.dart';
import 'screens/admin_screen.dart';
import 'screens/chat_screen.dart';
import 'screens/settings_screen.dart';
import 'src/server_form.dart';
import 'src/session.dart';
import 'src/store.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  runApp(SuiXingApp(store: DeviceStore()));
}

class SuiXingApp extends StatefulWidget {
  const SuiXingApp({super.key, required this.store});

  final SessionStore store;

  @override
  State<SuiXingApp> createState() => _SuiXingAppState();
}

class _SuiXingAppState extends State<SuiXingApp> {
  late final _session = AppSession(widget.store, onSignedOut: _signedOut);
  var _messenger = GlobalKey<ScaffoldMessengerState>();
  String? _startupError;
  String _page = 'startup';
  bool _editing = false;
  late _PageBridge _bridge;
  int _generation = 0;

  @override
  void initState() {
    super.initState();
    _restore();
  }

  Future<void> _restore() async {
    if (_page != 'startup') _show('startup');
    _startupError = null;
    try {
      final ready = await _session.restore();
      if (mounted) _show(ready ? (_session.signedIn ? 'chat' : 'auth') : 'server');
    } on ApiException catch (error) {
      if (!mounted) return;
      _startupError = error.message;
      _show('server');
    }
  }

  Future<void> _connect(String address) async {
    setState(() {
      _editing = false;
      _startupError = null;
    });
    await _session.connect(address);
    if (mounted) _show(_session.signedIn ? 'chat' : 'auth');
  }

  void _show(String page, {String draft = ''}) {
    if (!mounted) return;
    FocusManager.instance.primaryFocus?.unfocus();
    _messenger = GlobalKey<ScaffoldMessengerState>();
    setState(() {
      _generation++;
      _page = page;
      _bridge = _PageBridge(this, draft);
    });
  }

  void _refreshView() => setState(() {});

  void _navigate(String page) {
    if (!const {'auth', 'settings', 'chat', 'jobs', 'library', 'admin'}.contains(page)) return;
    final target = _session.signedIn ? (page == 'auth' ? 'chat' : page) : 'auth';
    if (target != _page) _show(target);
  }

  void _notify(String message) {
    if (!mounted || message.trim().isEmpty) return;
    if (_messenger.currentState == null) {
      final generation = _generation;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (generation == _generation && _messenger.currentState != null) {
          _notify(message);
        }
      });
      return;
    }
    _messenger.currentState
      ?..clearSnackBars()
      ..showSnackBar(SnackBar(content: Text(message)));
  }

  void _signedOut(String reason) {
    if (!mounted || _page == 'startup' || _page == 'server') return;
    _show('auth');
    _notify(reason);
  }

  Future<void> _logout(BuildContext context) async {
    final generation = _generation;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialog) => AlertDialog(
        title: const Text('退出当前账号？'),
        content: const Text('本机会清除登录信息。服务器上已开始的对话任务将继续运行。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialog, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(dialog, true),
            child: const Text('退出登录'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted || _generation != generation) return;
    try {
      await _session.api('logout', {});
    } on ApiException catch (error) {
      if (mounted && _page == 'auth') _notify(error.message);
    }
  }

  Widget _home(BuildContext context) {
    if (_page == 'startup') {
      return const Scaffold(
        body: Center(child: CircularProgressIndicator(semanticsLabel: '正在恢复连接')),
      );
    }
    if (_page == 'server') {
      return ServerForm(
        initial: _session.address ?? '',
        connect: _connect,
        error: _startupError,
        retry: _startupError == null ? null : _restore,
        cancel: _editing ? () => _show('auth') : null,
      );
    }
    final signedIn = _page != 'auth';
    final inChat = _page == 'chat';
    final origin = Uri.parse(_session.address!);
    return PopScope(
      canPop: !signedIn || inChat,
      onPopInvokedWithResult: (popped, _) {
        if (!popped && signedIn && !inChat) _navigate('chat');
      },
      child: Scaffold(
        appBar: AppBar(
          toolbarHeight: 52,
          titleSpacing: 16,
          title: Row(
            children: [
              Icon(origin.scheme == 'https' ? Icons.lock_outline : Icons.code,
                  size: 17),
              const SizedBox(width: 8),
              Flexible(
                child: Text(
                  origin.authority,
                  style: Theme.of(context).textTheme.titleSmall,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ],
          ),
          actions: [
            if (!signedIn)
              TextButton(
                onPressed: () {
                  _editing = true;
                  _show('server');
                },
                child: const Text('更换服务器'),
              )
            else ...[
              IconButton(
                tooltip: inChat ? '连接设置' : '返回对话',
                onPressed: () => _navigate(inChat ? 'settings' : 'chat'),
                icon: Icon(inChat ? Icons.tune : Icons.chat_bubble_outline),
              ),
              PopupMenuButton<String>(
                tooltip: '更多功能',
                onSelected: _navigate,
                itemBuilder: (_) => [
                  const PopupMenuItem(value: 'library', child: Text('资料库与记忆')),
                  const PopupMenuItem(value: 'jobs', child: Text('云任务')),
                  const PopupMenuItem(value: 'settings', child: Text('连接与账号')),
                  if (_session.state['User']?['Admin'] == true)
                    const PopupMenuItem(value: 'admin', child: Text('账号管理')),
                ],
              ),
              IconButton(
                tooltip: '退出登录',
                onPressed: () => _logout(context),
                icon: const Icon(Icons.logout),
              ),
            ],
          ],
        ),
        body: SafeArea(
          top: false,
          child: switch (_page) {
            'settings' => SettingsScreen(bridge: _bridge),
            'chat' => ChatScreen(bridge: _bridge),
            'jobs' => JobsScreen(bridge: _bridge),
            'library' => LibraryScreen(bridge: _bridge),
            'admin' => AdminScreen(bridge: _bridge),
            _ => AuthScreen(bridge: _bridge),
          },
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    ThemeData theme(Brightness brightness) => ThemeData(
      colorScheme: ColorScheme.fromSeed(
        seedColor: const Color(0xff0b685a),
        brightness: brightness,
      ),
      useMaterial3: true,
    );
    return MaterialApp(
      // Remove old routes (including modal dialogs) on every page change.
      key: ValueKey(_generation),
      scaffoldMessengerKey: _messenger,
      title: '随行助手',
      debugShowCheckedModeBanner: false,
      theme: theme(Brightness.light),
      darkTheme: theme(Brightness.dark),
      locale: const Locale('zh', 'CN'),
      supportedLocales: const [Locale('zh', 'CN')],
      localizationsDelegates: GlobalMaterialLocalizations.delegates,
      home: Builder(builder: _home),
    );
  }
}

/// A disposed screen must not send a delayed poll using a new account's
/// credentials or navigate away from the current page.
class _PageBridge implements AppBridge, DraftBridge {
  _PageBridge(this._app, this._draft);
  String _draft;
  @override
  String takeDraft() {
    final text = _active ? _draft : '';
    _draft = '';
    return text;
  }
  @override
  void openDraft(String page, String text) {
    if (!_active || !_app._session.signedIn) return;
    if (page == 'jobs') {
      if (state['User']?['Admin'] != true) return;
    } else if (page == 'chat') {
      final profiles = (state['Profiles'] as List? ?? []).whereType<Json>();
      if (!profiles.any((p) => p['CanList'] == true && (p['Models'] as List?)?.isNotEmpty == true)) {
        notify('请先在连接设置中配置可用模型。');
        return;
      }
    } else {
      return;
    }
    _app._show(page, draft: text);
  }

  final _SuiXingAppState _app;
  bool get _active => _app.mounted && identical(_app._bridge, this);

  @override
  Json get state => _active ? _app._session.state : const {};

  @override
  Rpc get api => _call;

  Future<dynamic> _call(String path, Json body) async {
    if (!_active) throw const ApiException('页面已关闭');
    final data = await _app._session.api(path, body);
    if (!_active && path != 'logout' && path != 'password') {
      throw const ApiException('页面已关闭');
    }
    return data;
  }

  @override
  Future<Json> refresh() async {
    if (!_active) throw const ApiException('页面已关闭');
    final data = await _app._session.refresh();
    if (!_active) throw const ApiException('页面已关闭');
    _app._refreshView();
    return data;
  }

  @override
  void navigate(String page) {
    if (_active) _app._navigate(page);
  }

  @override
  void notify(String message) {
    if (_active) _app._notify(message);
  }

  @override
  String newRequestId() => uuidV4();
}
