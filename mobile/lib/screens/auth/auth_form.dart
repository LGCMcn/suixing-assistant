part of '../auth_screen.dart';

class _AuthForm extends StatefulWidget {
  const _AuthForm({
    super.key,
    required this.mode,
    required this.name,
    required this.busy,
    required this.submit,
    required this.clearError,
  });

  final _Mode mode;
  final TextEditingController name;
  final bool busy;
  final void Function(_Mode, Json) submit;
  final VoidCallback clearError;

  @override
  State<_AuthForm> createState() => _AuthFormState();
}

class _AuthFormState extends State<_AuthForm> {
  // Same alphabet and Unicode code-point limits as main.go's uname.
  static final _username = RegExp(
    r'^[a-zA-Z0-9_\p{Script=Han}.-]{2,40}$',
    unicode: true,
  );

  final _form = GlobalKey<FormState>();
  final _password = TextEditingController();
  final _code = TextEditingController();
  final _confirmFocus = FocusNode();
  final _codeFocus = FocusNode();
  bool _showPassword = false;
  bool _showConfirmation = false;
  bool _validateOnEdit = false;

  bool get _creating => widget.mode != _Mode.login;

  Json get _body => {
    'Name': widget.name.text.trim(),
    'Password': _password.text,
    'Code': widget.mode.codeLabel == null ? '' : _code.text.trim(),
  };

  @override
  void dispose() {
    _password.dispose();
    _code.dispose();
    _confirmFocus.dispose();
    _codeFocus.dispose();
    super.dispose();
  }

  void _submit() {
    if (!mounted || widget.busy) return;
    final invalid = _form.currentState!.validateGranularly();
    if (invalid.isNotEmpty) {
      setState(() => _validateOnEdit = true);
      final first = invalid.first;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (first.mounted) {
          Scrollable.ensureVisible(first.context, alignment: 0.3);
        }
      });
      return;
    }
    setState(() {
      _showPassword = false;
      _showConfirmation = false;
    });
    widget.submit(widget.mode, _body);
  }

  String? _validatePassword(String? value) {
    final password = value ?? '';
    if (password.trim().isEmpty) return '请输入密码';
    if (_creating) {
      if (password.trim().runes.length < 12) return '密码至少需要 12 个字符';
      if (utf8.encode(password).length > 512) return '密码不能超过 512 字节';
    } else if (utf8.encode(jsonEncode(_body)).length > 32768) {
      return '密码过长，请检查输入';
    }
    return null;
  }

  String? _validateCode(String? value) {
    final label = widget.mode.codeLabel;
    if (value == null || value.trim().isEmpty) return '请输入$label';
    if (utf8.encode(jsonEncode(_body)).length > 32768) {
      return '${label}过长，请检查输入';
    }
    return null;
  }

  String? _validateConfirmation(String? value) {
    if (value == null || value.isEmpty) return '请再次输入密码';
    return value == _password.text ? null : '两次输入的密码不一致';
  }

  InputDecoration _decoration(String label, {String? hint, Widget? suffix}) {
    return InputDecoration(
      labelText: label,
      hintText: hint,
      suffixIcon: suffix,
      errorMaxLines: 3,
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(12)),
    );
  }

  Widget _passwordField({bool confirm = false}) {
    final visible = confirm ? _showConfirmation : _showPassword;
    final label = confirm ? '确认密码' : '密码';
    final last = !_creating || (confirm && widget.mode.codeLabel == null);
    return SecretInput((showCursor, formatters) => TextFormField(
      showCursor: visible || showCursor,
      inputFormatters: visible ? null : formatters,
      controller: confirm ? null : _password,
      focusNode: confirm ? _confirmFocus : null,
      enabled: !widget.busy,
      obscureText: !visible,
      autocorrect: false,
      smartDashesType: SmartDashesType.disabled,
      smartQuotesType: SmartQuotesType.disabled,
      enableSuggestions: false,
      enableIMEPersonalizedLearning: false,
      keyboardType: TextInputType.visiblePassword,
      autofillHints: [
        _creating ? AutofillHints.newPassword : AutofillHints.password,
      ],
      textInputAction: last ? TextInputAction.done : TextInputAction.next,
      onEditingComplete: last
          ? null
          : () => (confirm ? _codeFocus : _confirmFocus).requestFocus(),
      onFieldSubmitted: last ? (_) => _submit() : null,
      decoration: _decoration(
        label,
        hint: confirm ? '再次输入密码' : (_creating ? '至少 12 个字符' : null),
        suffix: IconButton(
          tooltip: visible ? '隐藏$label' : '显示$label',
          onPressed: widget.busy
              ? null
              : () => setState(() {
                  if (confirm) {
                    _showConfirmation = !visible;
                  } else {
                    _showPassword = !visible;
                  }
                }),
          icon: Icon(visible ? Icons.visibility_off : Icons.visibility),
        ),
      ),
      validator: confirm ? _validateConfirmation : _validatePassword,
    ));
  }

  @override
  Widget build(BuildContext context) {
    return AutofillGroup(
      onDisposeAction: AutofillContextAction.cancel,
      child: Form(
        key: _form,
        onChanged: widget.clearError,
        autovalidateMode: _validateOnEdit
            ? AutovalidateMode.onUserInteraction
            : AutovalidateMode.disabled,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            TextFormField(
              controller: widget.name,
              enabled: !widget.busy,
              autocorrect: false,
              enableSuggestions: false,
              textInputAction: TextInputAction.next,
              autofillHints: [
                _creating ? AutofillHints.newUsername : AutofillHints.username,
              ],
              decoration: _decoration('用户名', hint: '2–40 个字符'),
              validator: (value) => _username.hasMatch(value?.trim() ?? '')
                  ? null
                  : '请输入 2–40 个汉字、英文字母、数字、点、横线或下划线',
            ),
            const SizedBox(height: 18),
            _passwordField(),
            if (_creating) ...[
              const SizedBox(height: 18),
              _passwordField(confirm: true),
            ],
            if (widget.mode.codeLabel != null) ...[
              const SizedBox(height: 18),
              SecretInput((showCursor, formatters) => TextFormField(
                showCursor: showCursor,
                inputFormatters: formatters,
                controller: _code,
                focusNode: _codeFocus,
                enabled: !widget.busy,
                obscureText: true,
                autocorrect: false,
                enableSuggestions: false,
                enableIMEPersonalizedLearning: false,
                autofillHints: null,
                keyboardType: TextInputType.visiblePassword,
                decoration: _decoration(widget.mode.codeLabel!),
                validator: _validateCode,
                textInputAction: TextInputAction.done,
                onFieldSubmitted: (_) => _submit(),
              )),
            ],
            const SizedBox(height: 22),
            _SubmitButton(
              action: widget.mode.action,
              busy: widget.busy,
              onPressed: _submit,
            ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
  }
}

class _SubmitButton extends StatelessWidget {
  const _SubmitButton({
    required this.action,
    required this.busy,
    required this.onPressed,
  });

  final String action;
  final bool busy;
  final VoidCallback onPressed;

  @override
  Widget build(BuildContext context) {
    return FilledButton(
      onPressed: busy ? null : onPressed,
      style: FilledButton.styleFrom(
        minimumSize: const Size(0, 50),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      ),
      child: busy
          ? const SizedBox.square(
              dimension: 20,
              child: CircularProgressIndicator(
                strokeWidth: 2,
                semanticsLabel: '正在处理',
              ),
            )
          : Text(action),
    );
  }
}
