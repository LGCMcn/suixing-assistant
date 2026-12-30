import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../bridge.dart';
import '../src/secret_input.dart';

part 'auth/auth_form.dart';

enum _Mode {
  login('login', '欢迎回来', '登录'),
  setup('setup', '首次设置', '创建管理员', '初始化码'),
  invite('register', '邀请注册', '注册并登录', '邀请码'),
  open('register', '创建账号', '注册并登录');

  const _Mode(this.path, this.title, this.action, [this.codeLabel]);

  final String path;
  final String title;
  final String action;
  final String? codeLabel;

  static _Mode? creation(Json state) {
    if (state['Setup'] == true) return setup;
    return switch (state['Mode']) {
      'invite' => invite,
      'open' => open,
      _ => null,
    };
  }
}

class AuthScreen extends StatelessWidget {
  const AuthScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final dark = colors.brightness == Brightness.dark;
    return Scaffold(
      body: DecoratedBox(
        decoration: BoxDecoration(
          gradient: RadialGradient(
            center: Alignment.topLeft,
            radius: 1.2,
            colors: dark
                ? [colors.primaryContainer, colors.surface]
                : const [Color(0xffd9eee3), Color(0xfff0f5f3)],
          ),
        ),
        child: SafeArea(
          child: Center(
            child: SingleChildScrollView(
              keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
              padding: const EdgeInsets.all(16),
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 438),
                child: Card(
                  margin: EdgeInsets.zero,
                  color: dark ? colors.surface : Colors.white,
                  surfaceTintColor: Colors.transparent,
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(24),
                    side: BorderSide(color: colors.outlineVariant),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(22),
                    // A different server must never inherit input or callbacks.
                    child: _AuthPanel(key: ObjectKey(bridge), bridge: bridge),
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _AuthPanel extends StatefulWidget {
  const _AuthPanel({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  State<_AuthPanel> createState() => _AuthPanelState();
}

class _AuthPanelState extends State<_AuthPanel> {
  final _name = TextEditingController();
  final _errorKey = GlobalKey();
  _Mode? _registration;
  int _accepted = 0;
  bool _busy = false;
  bool _refreshOnly = false;
  String? _error;

  _Mode? get _creation => _Mode.creation(widget.bridge.state);

  _Mode get _mode {
    final option = _creation;
    if (option != null && (option == _Mode.setup || option == _registration)) {
      return option;
    }
    return _Mode.login;
  }

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  void _switchMode() {
    if (_busy) return;
    FocusScope.of(context).unfocus();
    setState(() {
      _registration = _mode == _Mode.login ? _creation : null;
      _error = null;
    });
  }

  void _showError(String message) {
    setState(() => _error = message);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final target = _errorKey.currentContext;
      if (target != null) Scrollable.ensureVisible(target, alignment: 0.5);
    });
  }

  // No credentials means refresh only, including recovery after an accepted
  // setup or registration. A one-time code must never be submitted twice.
  Future<void> _submit([_Mode? mode, Json? credentials]) async {
    if (_busy) return;
    if (mode != null && mode != _mode) {
      _showError('注册方式已变更，请重新确认。');
      return;
    }

    FocusScope.of(context).unfocus();
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final bridge = widget.bridge;
      if (mode != null) {
        final result = await bridge.api(mode.path, credentials!);
        if (!mounted) return;
        if (result is! Json || result['ok'] != true) {
          throw Exception('未能确认提交结果，请刷新账号状态。');
        }
        TextInput.finishAutofillContext();
        setState(() {
          // A fast refresh may finish before the next frame. Always discard
          // the previous secret fields even if we return to the same mode.
          _accepted++;
          _registration = null;
          _refreshOnly = true;
        });
      }

      final state = await bridge.refresh();
      if (!mounted) return;
      final user = state['User'];
      if (user is Json && user['Disabled'] != true && state['Setup'] != true) {
        bridge.navigate('chat');
      } else if (_refreshOnly) {
        _refreshOnly = false;
        _showError('登录状态已失效，请重新登录。');
      } else {
        _registration = null;
      }
    } catch (error) {
      if (!mounted) return;
      // AppBridge supplies a short, sanitized message for transport failures.
      final message = error.toString().replaceFirst('Exception: ', '');
      _showError(message.trim().isEmpty ? '请求失败，请稍后重试。' : message);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String get _description => switch (_mode) {
    _Mode.setup => '请使用服务端的一次性初始化码，创建首个管理员账号。',
    _Mode.invite => '请输入管理员发给你的一次性邀请码。',
    _Mode.open => '设置用户名和密码，注册后即可开始对话。',
    _Mode.login when _creation == null => '当前未开放注册，请使用已有账号登录。',
    _Mode.login => '登录随行助手，继续你的对话。',
  };

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final mode = _mode;
    final canSwitch = _creation != null && mode != _Mode.setup;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            const CustomPaint(size: Size.square(40), painter: _BrandMark()),
            const SizedBox(width: 12),
            Expanded(
              child: Text(
                '随行助手',
                style: theme.textTheme.titleLarge?.copyWith(
                  fontWeight: FontWeight.bold,
                ),
              ),
            ),
            if (!_refreshOnly)
              IconButton(
                tooltip: '刷新账号状态',
                onPressed: _busy ? null : _submit,
                icon: const Icon(Icons.refresh),
              ),
          ],
        ),
        const SizedBox(height: 20),
        Text(
          _refreshOnly ? '确认登录状态' : mode.title,
          style: theme.textTheme.headlineSmall?.copyWith(
            fontWeight: FontWeight.bold,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          _refreshOnly ? '信息已提交，只需刷新登录状态。' : _description,
          style: theme.textTheme.bodyMedium?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
        const SizedBox(height: 24),
        if (!_refreshOnly)
          _AuthForm(
            key: ValueKey((mode, _accepted)),
            mode: mode,
            name: _name,
            busy: _busy,
            submit: _submit,
            clearError: () {
              if (_error != null) setState(() => _error = null);
            },
          ),
        if (_error != null)
          Semantics(
            key: _errorKey,
            liveRegion: true,
            child: Padding(
              padding: const EdgeInsets.only(bottom: 12),
              child: Text(
                _error!,
                style: TextStyle(color: theme.colorScheme.error),
              ),
            ),
          ),
        if (_refreshOnly)
          _SubmitButton(action: '重试刷新', busy: _busy, onPressed: _submit)
        else if (canSwitch)
          TextButton(
            onPressed: _busy ? null : _switchMode,
            child: Text(
              mode == _Mode.login
                  ? (_creation == _Mode.invite ? '使用邀请码注册' : '注册新账号')
                  : '已有账号？返回登录',
            ),
          ),
      ],
    );
  }
}

// Draw the existing web/mark.svg geometry without an asset or SVG dependency.
class _BrandMark extends CustomPainter {
  const _BrandMark();

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()..color = const Color(0xff0b685a);
    canvas.drawRRect(
      RRect.fromRectAndRadius(Offset.zero & size, const Radius.circular(13)),
      paint,
    );
    canvas.drawCircle(
      const Offset(20, 20),
      4,
      paint..color = const Color(0xffc1f4cc),
    );
    paint
      ..color = const Color(0xffeafffa)
      ..style = PaintingStyle.stroke
      ..strokeCap = StrokeCap.round
      ..strokeWidth = 2.3;
    canvas.drawCircle(const Offset(20, 20), 4, paint);
    canvas.save();
    for (var i = 0; i < 2; i++) {
      canvas.drawPath(
        Path()
          ..moveTo(7, 23)
          ..arcToPoint(const Offset(27, 9), radius: const Radius.circular(13)),
        paint,
      );
      canvas.drawCircle(const Offset(9, 28), 2.4, paint);
      canvas.translate(40, 40);
      canvas.scale(-1, -1);
    }
    canvas.restore();
  }

  @override
  bool shouldRepaint(_BrandMark oldDelegate) => false;
}
