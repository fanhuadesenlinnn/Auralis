import 'package:flutter/material.dart';

import '../../core/config/app_config.dart';
import '../../core/network/subsonic_client.dart';

class LoginScreen extends StatefulWidget {
  final AppConfig config;
  final VoidCallback onConnected;

  const LoginScreen({
    super.key,
    required this.config,
    required this.onConnected,
  });

  @override
  State<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends State<LoginScreen> {
  final _urlCtrl = TextEditingController(text: 'http://localhost:8080');
  final _userCtrl = TextEditingController(text: 'admin');
  final _passCtrl = TextEditingController();
  bool _loading = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    final c = widget.config.credentials;
    if (c.serverUrl.isNotEmpty) _urlCtrl.text = c.serverUrl;
    if (c.username.isNotEmpty) _userCtrl.text = c.username;
    if (c.password.isNotEmpty) _passCtrl.text = c.password;
  }

  @override
  void dispose() {
    _urlCtrl.dispose();
    _userCtrl.dispose();
    _passCtrl.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    final creds = ServerCredentials(
      serverUrl: _urlCtrl.text.trim(),
      username: _userCtrl.text.trim(),
      password: _passCtrl.text,
    );
    if (!creds.isValid) {
      setState(() {
        _loading = false;
        _error = '请完整填写服务端地址、用户名和密码';
      });
      return;
    }

    try {
      final client = SubsonicClient(creds);
      await client.ping();
      await widget.config.saveCredentials(creds);
      widget.onConnected();
    } catch (e) {
      setState(() {
        _error = '连接失败：$e';
      });
    } finally {
      if (mounted) {
        setState(() => _loading = false);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420),
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Icon(Icons.library_music_rounded,
                    size: 56, color: Theme.of(context).colorScheme.primary),
                const SizedBox(height: 12),
                Text(
                  '连接 OpenMusic 服务器',
                  textAlign: TextAlign.center,
                  style: Theme.of(context).textTheme.headlineSmall?.copyWith(fontWeight: FontWeight.bold),
                ),
                const SizedBox(height: 6),
                Text(
                  '使用 OpenSubsonic Token + Salt 鉴权协议安全连接',
                  textAlign: TextAlign.center,
                  style: Theme.of(context).textTheme.bodySmall,
                ),
                const SizedBox(height: 24),
                TextField(
                  controller: _urlCtrl,
                  decoration: const InputDecoration(
                    labelText: '服务端地址',
                    hintText: 'http://localhost:8080',
                    border: OutlineInputBorder(),
                  ),
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: _userCtrl,
                  decoration: const InputDecoration(
                    labelText: '用户名',
                    border: OutlineInputBorder(),
                  ),
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: _passCtrl,
                  obscureText: true,
                  decoration: const InputDecoration(
                    labelText: '密码',
                    border: OutlineInputBorder(),
                  ),
                ),
                if (_error != null) ...[
                  const SizedBox(height: 12),
                  Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                ],
                const SizedBox(height: 20),
                FilledButton(
                  onPressed: _loading ? null : _submit,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: 14),
                    child: _loading
                        ? const SizedBox(
                            height: 18,
                            width: 18,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Text('测试连接并登录'),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
