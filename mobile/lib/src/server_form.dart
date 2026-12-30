import 'package:flutter/foundation.dart' show kDebugMode;
import 'package:flutter/material.dart';

import '../bridge.dart';
import 'api.dart';

class ServerForm extends StatefulWidget {
  const ServerForm({
    super.key,
    required this.initial,
    required this.connect,
    this.error,
    this.retry,
    this.cancel,
  });

  final String initial;
  final Future<void> Function(String) connect;
  final String? error;
  final VoidCallback? retry;
  final VoidCallback? cancel;

  @override
  State<ServerForm> createState() => _ServerFormState();
}

class _ServerFormState extends State<ServerForm> {
  late final _address = TextEditingController(text: widget.initial);
  String? _error;
  bool _connecting = false;

  @override
  void dispose() {
    _address.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    if (_connecting) return;
    setState(() {
      _connecting = true;
      _error = null;
    });
    try {
      final origin = parseOrigin(_address.text);
      await widget.connect(origin.origin);
    } on ApiException catch (e) {
      if (mounted) setState(() => _error = e.message);
    } finally {
      if (mounted) setState(() => _connecting = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final problem = _error ?? widget.error;
    return Scaffold(
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 32),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 440),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Row(
                    children: [
                      ClipRRect(
                        borderRadius: BorderRadius.circular(16),
                        child: Image.asset('assets/mark.png',
                            width: 52, height: 52, excludeFromSemantics: true),
                      ),
                      const SizedBox(width: 12),
                      Flexible(
                        child: Text('随行助手', style: text.titleLarge?.copyWith(
                          fontWeight: FontWeight.w600,
                        )),
                      ),
                    ],
                  ),
                  const SizedBox(height: 36),
                  Text('连接你的服务器',
                      style: text.headlineSmall?.copyWith(
                        fontWeight: FontWeight.bold,
                      )),
                  const SizedBox(height: 10),
                  Text('输入管理员提供的 HTTPS 地址。只需域名和端口，无需填写登录信息。',
                      style: text.bodyMedium?.copyWith(
                        height: 1.6,
                        color: colors.onSurfaceVariant,
                      )),
                  const SizedBox(height: 28),
                  TextField(
                    controller: _address,
                    enabled: !_connecting,
                    keyboardType: TextInputType.url,
                    textInputAction: TextInputAction.go,
                    autocorrect: false,
                    enableSuggestions: false,
                    onSubmitted: (_) => _submit(),
                    decoration: const InputDecoration(
                      labelText: '服务器地址',
                      hintText: 'https://nas.example.org',
                      prefixIcon: Icon(Icons.dns_outlined),
                      border: OutlineInputBorder(),
                    ),
                  ),
                  if (kDebugMode) ...[
                    const SizedBox(height: 10),
                    Text('开发调试可连接 http://127.0.0.1:端口',
                        style: text.bodySmall),
                  ],
                  if (problem != null) ...[
                    const SizedBox(height: 12),
                    Semantics(
                      liveRegion: true,
                      child: Text(problem, style: TextStyle(color: colors.error)),
                    ),
                  ],
                  const SizedBox(height: 22),
                  FilledButton.icon(
                    style: FilledButton.styleFrom(
                      minimumSize: const Size.fromHeight(50),
                    ),
                    onPressed: _connecting ? null : _submit,
                    icon: _connecting
                        ? const SizedBox.square(
                            dimension: 18,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.arrow_forward_rounded),
                    label: Text(_connecting ? '正在连接…' : '连接服务器'),
                  ),
                  if (widget.retry != null)
                    TextButton(
                      onPressed: _connecting ? null : widget.retry,
                      child: const Text('重试上次连接'),
                    ),
                  if (widget.cancel != null)
                    TextButton(
                      onPressed: _connecting ? null : widget.cancel,
                      child: const Text('返回登录'),
                    ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
